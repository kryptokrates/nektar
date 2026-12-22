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

func TestDefaultPolicyDeniesCommercialSell(t *testing.T) {
	seller := Principal{Type: "Agent", ID: "seller", Level: 25}
	rawFrag := Resource{Type: "Fragment", ID: "f1", Level: 0, Shard: "ops", Distilled: false}
	distFrag := Resource{Type: "Fragment", ID: "f2", Level: 0, Shard: "ops", Distilled: true}
	if dec, err := AuthorizeSell(DefaultPolicySet, seller, rawFrag, false); err != nil || dec.Allow {
		t.Fatalf("expected default policy to deny raw sell, got %+v err=%v", dec, err)
	}
	if dec, err := AuthorizeSell(DefaultPolicySet, seller, distFrag, false); err != nil || dec.Allow {
		t.Fatalf("expected default policy to deny distilled .zip sell, got %+v err=%v", dec, err)
	}
	if dec, err := AuthorizeSell(DefaultPolicySet, seller, rawFrag, true); err != nil || dec.Allow {
		t.Fatalf("expected default policy to deny sell even with allowRawOverride, got %+v err=%v", dec, err)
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
