package policy

import "testing"

func TestAuthorizeFailsClosedOnInvalidPolicySyntax(t *testing.T) {
	badPolicy := `permit(P, "read", R) :- unstratified_bad_syntax(`
	dec, err := AuthorizeWithContextMap(badPolicy, Principal{Type: "Agent", ID: "a", Level: 10}, "read", Resource{
		Type: "Fragment", ID: "f1", Level: 0, Shard: "s", Class: "c",
	}, nil)
	if err == nil || dec.Allow {
		t.Fatalf("expected fail-closed error on invalid PolicyDAG rule, got allow=%v err=%v", dec.Allow, err)
	}
}
