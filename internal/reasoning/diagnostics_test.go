package reasoning

import (
	"strings"
	"testing"
)

func TestParseGroundFactErrActionableDiagnostics(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantSub string
	}{
		{
			name:    "empty",
			raw:     "   ",
			wantSub: "empty ground atom",
		},
		{
			name:    "multiline",
			raw:     "a(\"1\")\nb(\"2\")",
			wantSub: "single line",
		},
		{
			name:    "horn_rule",
			raw:     `can_spend(A, C, Amt) :- agent_role(A, "trader").`,
			wantSub: "not a Horn rule",
		},
		{
			name:    "transform_pipeline",
			raw:     `foo("x") |> do fn:group_by().`,
			wantSub: "transform pipeline",
		},
		{
			name:    "uppercase_variable",
			raw:     `tx_limit(EUR, 5000)`,
			wantSub: "unquoted variable",
		},
		{
			name:    "float_literal",
			raw:     `tx_limit("eur", 4500.50)`,
			wantSub: "float64",
		},
		{
			name:    "unquoted_bareword_syntax",
			raw:     `tx_limit(eur, bad syntax)`,
			wantSub: "invalid ground atom syntax",
		},
		{
			name:    "infix_comparison",
			raw:     `tx_limit("eur") <= 5000`,
			wantSub: "comparison operators",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := ParseGroundFact(tc.raw); ok {
				t.Fatalf("expected ParseGroundFact(%q) to fail", tc.raw)
			}
			_, err := ParseGroundFactErr(tc.raw)
			if err == nil {
				t.Fatalf("expected ParseGroundFactErr(%q) to return an error", tc.raw)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("ParseGroundFactErr(%q) = %q, want substring %q", tc.raw, err.Error(), tc.wantSub)
			}
		})
	}
}
