package policy

import "testing"

func TestAuthorizeFailsClosedOnInvalidPolicySyntax(t *testing.T) {
	badPolicy := `permit(P, "read", R) :- unstratified_bad_syntax(`
	dec, err := Authorize(badPolicy, Principal{Type: "Agent", ID: "a", Level: 10}, "read", Resource{
		Type: "Fragment", ID: "f1", Level: 0, Shard: "s", Class: "c",
	})
	if err == nil || dec.Allow {
		t.Fatalf("expected fail-closed error on invalid PolicyDAG rule, got allow=%v err=%v", dec.Allow, err)
	}
}

func TestAuthorizeSellEnforcesDistilledAndPrivateCodeGuards(t *testing.T) {
	seller := Principal{Type: "Agent", ID: "seller", Level: 1}
	rawFrag := Resource{Type: "Fragment", ID: "f1", Level: 0, Shard: "ops", Distilled: false}
	distFrag := Resource{Type: "Fragment", ID: "f2", Level: 0, Shard: "ops", Distilled: true}
	codeFrag := Resource{Type: "Fragment", ID: "f3", Level: 0, Shard: "code-app", Distilled: true}
	highFrag := Resource{Type: "Fragment", ID: "f4", Level: 5, Shard: "ops", Distilled: true}

	if dec, err := AuthorizeSell(DefaultPolicySet, seller, rawFrag, false); err != nil || dec.Allow {
		t.Fatalf("expected raw sell denied without allowRawOverride, got %+v err=%v", dec, err)
	}
	if dec, err := AuthorizeSell(DefaultPolicySet, seller, distFrag, false); err != nil || !dec.Allow {
		t.Fatalf("expected distilled sell allowed, got %+v err=%v", dec, err)
	}
	if dec, err := AuthorizeSell(DefaultPolicySet, seller, rawFrag, true); err != nil || !dec.Allow {
		t.Fatalf("expected raw sell allowed with allowRawOverride, got %+v err=%v", dec, err)
	}
	if dec, err := AuthorizeSell(DefaultPolicySet, seller, codeFrag, false); err != nil || dec.Allow {
		t.Fatalf("expected code-* sell forbidden without allowRawOverride, got %+v err=%v", dec, err)
	}
	if dec, err := AuthorizeSell(DefaultPolicySet, seller, highFrag, true); err != nil || dec.Allow {
		t.Fatalf("expected high-level sell denied for low-level seller, got %+v err=%v", dec, err)
	}
}

func TestProveLevelIsolationRejectsInvalidRange(t *testing.T) {
	if ok, _, _, err := ProveLevelIsolation(DefaultPolicySet, 5, 5); err == nil || ok {
		t.Fatalf("expected error when minLevel == fragmentLevel, got ok=%v err=%v", ok, err)
	}
	if ok, _, _, err := ProveLevelIsolation(DefaultPolicySet, 0, maxLevelIsolationSpan+1); err == nil || ok {
		t.Fatalf("expected error when span exceeds maxLevelIsolationSpan, got ok=%v err=%v", ok, err)
	}
}
