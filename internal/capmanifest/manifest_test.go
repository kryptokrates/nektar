package capmanifest

import (
	"errors"
	"strings"
	"testing"
)

// TestBRC179OfficialVectors verifies all 5 normative BRC-179 Test Vectors byte-for-byte.
func TestBRC179OfficialVectors(t *testing.T) {
	baseCaps := []Capability{
		{ID: "example.agent-mcp.getBalance", Product: "example", Surface: "agent-mcp", Method: "getBalance", Tier: TierRead, Allow: nil},
		{ID: "example.agent-mcp.createAction", Product: "example", Surface: "agent-mcp", Method: "createAction", Tier: TierSpend, Allow: nil},
	}

	// Vector 1: tier defaults, no operator overlay.
	m1, err := NewManifest("1.0.0", "", baseCaps)
	if err != nil {
		t.Fatalf("Vector 1 NewManifest: %v", err)
	}
	wantPre1 := `{"capabilities":[{"enabled":false,"id":"example.agent-mcp.createAction","tier":"SPEND"},{"enabled":true,"id":"example.agent-mcp.getBalance","tier":"READ"}],"domain":"bsv-capability-manifest/v1"}`
	if got := string(m1.CanonicalPreimage()); got != wantPre1 {
		t.Fatalf("Vector 1 preimage mismatch:\n got: %s\nwant: %s", got, wantPre1)
	}
	const wantFP1 = "f99054c516d0a079194338004f5cb7439331374fa2c219f15c4691d4904f85fc"
	if got := m1.Fingerprint(); got != wantFP1 {
		t.Fatalf("Vector 1 fingerprint mismatch: got %s, want %s", got, wantFP1)
	}
	enf1, err := NewEnforcer(m1, wantFP1)
	if err != nil {
		t.Fatalf("Vector 1 NewEnforcer: %v", err)
	}
	if d := enf1.Decide("example.agent-mcp.getBalance"); d != DecisionAllow {
		t.Fatalf("Vector 1 getBalance: got %s, want ALLOW", d)
	}
	if d := enf1.Decide("example.agent-mcp.createAction"); d != DecisionDenyTierDefault {
		t.Fatalf("Vector 1 createAction: got %s, want DENY_TIER_DEFAULT", d)
	}
	if d := enf1.Decide("example.agent-mcp.sweepBsv"); d != DecisionDenyUnknown {
		t.Fatalf("Vector 1 sweepBsv: got %s, want DENY_UNKNOWN", d)
	}
	if err := enf1.Enforce("example.agent-mcp.sweepBsv"); !errors.Is(err, ErrCapabilityDenied) || !strings.Contains(err.Error(), "not declared in the capability manifest (fail-closed)") {
		t.Fatalf("Vector 1 Enforce undeclared: unexpected err=%v", err)
	}

	// Vector 2: operator allows the SPEND capability.
	m2, err := m1.ApplyOverlay(map[string]*bool{
		"example.agent-mcp.createAction": boolRef(true),
	})
	if err != nil {
		t.Fatalf("Vector 2 ApplyOverlay: %v", err)
	}
	const wantFP2 = "5f1cbe881b0df89e4c7f37f5e6d0b9cfe0156e1a8f7e7776e318e615e35a3d4e"
	if got := m2.Fingerprint(); got != wantFP2 {
		t.Fatalf("Vector 2 fingerprint mismatch: got %s, want %s", got, wantFP2)
	}
	enf2, err := NewEnforcer(m2, wantFP2)
	if err != nil {
		t.Fatalf("Vector 2 NewEnforcer: %v", err)
	}
	if d := enf2.Decide("example.agent-mcp.createAction"); d != DecisionAllow {
		t.Fatalf("Vector 2 createAction: got %s, want ALLOW", d)
	}

	// Vector 3: operator explicitly disables default-on READ capability.
	m3, err := m1.ApplyOverlay(map[string]*bool{
		"example.agent-mcp.getBalance": boolRef(false),
	})
	if err != nil {
		t.Fatalf("Vector 3 ApplyOverlay: %v", err)
	}
	const wantFP3 = "058a0c229fbd0a3830a45dfefecd0343e282f7200406ef58c62586c3679cdffa"
	if got := m3.Fingerprint(); got != wantFP3 {
		t.Fatalf("Vector 3 fingerprint mismatch: got %s, want %s", got, wantFP3)
	}
	enf3, err := NewEnforcer(m3, wantFP3)
	if err != nil {
		t.Fatalf("Vector 3 NewEnforcer: %v", err)
	}
	if d := enf3.Decide("example.agent-mcp.getBalance"); d != DecisionDenyOperator {
		t.Fatalf("Vector 3 getBalance: got %s, want DENY_OPERATOR", d)
	}

	// Vector 4: descriptions and grounded_in are NOT trust-bearing.
	docEdited := []Capability{
		{ID: "example.agent-mcp.getBalance", Product: "example", Surface: "agent-mcp", Method: "getBalance", Tier: TierRead, Description: "Changed prose <>&/", GroundedIn: "wallet/v2.go"},
		{ID: "example.agent-mcp.createAction", Product: "example", Surface: "agent-mcp", Method: "createAction", Tier: TierSpend, Description: "Another wording", GroundedIn: "wallet/spend.go"},
	}
	m4, err := NewManifest("9.9.9", "completely different note", docEdited)
	if err != nil {
		t.Fatalf("Vector 4 NewManifest: %v", err)
	}
	if got := m4.Fingerprint(); got != wantFP1 {
		t.Fatalf("Vector 4 description edit changed fingerprint: got %s, want %s", got, wantFP1)
	}

	// Vector 5: build-pin swap refusal (Vector 1 pin + Vector 2 manifest MUST refuse to construct!).
	if _, err := NewEnforcer(m2, wantFP1); !errors.Is(err, ErrManifestPinMismatch) {
		t.Fatalf("Vector 5 pin-swap must fail with ErrManifestPinMismatch, got %v", err)
	}
	if _, err := NewEnforcer(m1, ""); !errors.Is(err, ErrManifestPinMismatch) {
		t.Fatalf("empty build pin must fail with ErrManifestPinMismatch, got %v", err)
	}
}

func TestBRC179StrictValidationAndTamperDetection(t *testing.T) {
	// Reject string "false" in allow field (§7.1 truthiness footgun!).
	badAllow := `{"schema":"bsv-capability-manifest/v1","capabilities":[{"id":"a.b.c","product":"a","surface":"b","method":"c","tier":"READ","allow":"false"}]}`
	if _, err := ParseManifestJSON([]byte(badAllow)); !errors.Is(err, ErrManifestStructural) {
		t.Fatalf("string \"false\" in allow must fail with ErrManifestStructural, got %v", err)
	}

	// Reject stored fingerprint tampering (§8).
	tampered := `{"schema":"bsv-capability-manifest/v1","fingerprint":"0000000000000000000000000000000000000000000000000000000000000000","capabilities":[{"id":"example.agent-mcp.getBalance","product":"example","surface":"agent-mcp","method":"getBalance","tier":"READ"}]}`
	if _, err := ParseManifestJSON([]byte(tampered)); !errors.Is(err, ErrManifestTampered) {
		t.Fatalf("stored fingerprint tamper must fail with ErrManifestTampered, got %v", err)
	}

	// Reject id != product.surface.method (§4).
	badID := `{"schema":"bsv-capability-manifest/v1","capabilities":[{"id":"a.b.wrong","product":"a","surface":"b","method":"c","tier":"READ"}]}`
	if _, err := ParseManifestJSON([]byte(badID)); !errors.Is(err, ErrManifestStructural) {
		t.Fatalf("mismatched id must fail with ErrManifestStructural, got %v", err)
	}

	// Reject non-ASCII id (§4).
	nonASCII := `{"schema":"bsv-capability-manifest/v1","capabilities":[{"id":"a.b.caf\u00e9","product":"a","surface":"b","method":"caf\u00e9","tier":"READ"}]}`
	if _, err := ParseManifestJSON([]byte(nonASCII)); !errors.Is(err, ErrManifestStructural) {
		t.Fatalf("non-ASCII id must fail with ErrManifestStructural, got %v", err)
	}

	// Reject overlay referencing undeclared ID (§12).
	m, _ := NewManifest("1.0.0", "", []Capability{{ID: "a.b.c", Product: "a", Surface: "b", Method: "c", Tier: TierRead}})
	if _, err := m.ApplyOverlay(map[string]*bool{"a.b.undeclared": boolRef(true)}); !errors.Is(err, ErrManifestStructural) {
		t.Fatalf("overlay of undeclared id must fail with ErrManifestStructural, got %v", err)
	}
}

func TestBuiltinNektarManifestPinsAndDiff(t *testing.T) {
	for _, prof := range []string{"strict-readonly", "judge", "operator"} {
		m, pin, err := BuiltinManifestForProfile(prof)
		if err != nil {
			t.Fatalf("profile %s: %v", prof, err)
		}
		t.Logf("Nektar BRC-179 profile=%s computed=%s pinned=%s", prof, m.Fingerprint(), pin)
	}
	for _, prof := range []string{"strict-readonly", "judge", "operator"} {
		m, pin, err := BuiltinManifestForProfile(prof)
		if err != nil {
			t.Fatalf("profile %s: %v", prof, err)
		}
		enf, err := NewEnforcer(m, pin)
		if err != nil {
			t.Fatalf("profile %s build pin mismatch (re-pin if intentional): %v", prof, err)
		}
		if enf.Decide(CapMCPAdjudicate) != DecisionAllow || enf.Decide(CapMCPVerify) != DecisionAllow {
			t.Fatalf("profile %s must expose adjudicate and verify", prof)
		}
		if prof == "strict-readonly" {
			if enf.Decide(CapVaultCosign) != DecisionDenyTierDefault || enf.Decide(CapMCPAssertFact) != DecisionDenyTierDefault {
				t.Fatalf("strict-readonly must withhold OPS and SPEND tiers by default")
			}
		}
		if prof == "judge" {
			if enf.Decide(CapVaultCosign) != DecisionAllow || enf.Decide(CapAgentWalletCreateAction) != DecisionDenyTierDefault {
				t.Fatalf("judge profile exposure mismatch")
			}
		}
		raw, err := m.MarshalJSONDocument()
		if err != nil {
			t.Fatalf("MarshalJSONDocument(%s): %v", prof, err)
		}
		roundTrip, err := ParseManifestJSON(raw)
		if err != nil || roundTrip.Fingerprint() != m.Fingerprint() {
			t.Fatalf("round-trip ParseManifestJSON(%s): err=%v", prof, err)
		}
	}

	ro, _, _ := BuiltinManifestForProfile("strict-readonly")
	jd, _, _ := BuiltinManifestForProfile("judge")
	diff := DiffManifests(ro, jd)
	if !diff.Changed || len(diff.Modified) == 0 {
		t.Fatalf("expected non-empty diff between strict-readonly and judge profiles")
	}
}
