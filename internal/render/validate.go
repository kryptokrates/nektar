package render

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/kryptokrates/nektar/internal/core"
)

const maxTransitionBytes = 160

// forbiddenTransitionWords blocks negations, epistemic reversals, hedges, and sentiment inversions
// so an untrusted external LLM cannot inject "However, Alice actually hates this:" before a verified slot.
var forbiddenTransitionWords = map[string]bool{
	"not": true, "no": true, "never": true, "none": true, "neither": true, "nor": true,
	"without": true, "except": true, "unless": true, "however": true, "but": true,
	"although": true, "though": true, "despite": true, "contrary": true, "instead": true,
	"actually": true, "false": true, "wrong": true, "untrue": true, "denied": true,
	"reject": true, "rejected": true, "forbidden": true, "illegal": true, "invalid": true,
	"hate": true, "hates": true, "dislike": true, "dislikes": true, "fake": true,
	"unverified": true, "revoked": true, "expired": true, "cancelled": true, "canceled": true,
}

// ValidateTransitionText enforces the strict no-new-claims guard on untrusted LLM discourse glue.
// Allowed: short, neutral headings/connectors (<=160 bytes, zero digits/numbers, zero negations/reversals,
// zero control characters, zero bracketed citation spoofing like `[E999]`).
func ValidateTransitionText(text string) error {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return errors.New("render: empty transition block")
	}
	if len(clean) > maxTransitionBytes {
		return fmt.Errorf("render: transition exceeds %d bytes (%d)", maxTransitionBytes, len(clean))
	}
	for _, r := range clean {
		if unicode.IsDigit(r) {
			return fmt.Errorf("render: transition contains numeric digit %q (numbers forbidden in untrusted glue)", r)
		}
		if r == '[' || r == ']' || r == '{' || r == '}' {
			return fmt.Errorf("render: transition contains bracket character %q (citation/template spoofing forbidden)", r)
		}
		if unicode.IsControl(r) {
			return errors.New("render: transition contains control character")
		}
	}
	for _, tok := range splitWordsLower(clean) {
		if forbiddenTransitionWords[tok] || strings.HasSuffix(tok, "n't") {
			return fmt.Errorf("render: transition contains forbidden negation/reversal token %q", tok)
		}
	}
	return nil
}

func splitWordsLower(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, strings.ToLower(cur.String()))
			cur.Reset()
		}
	}
	for _, r := range s {
		if unicode.IsLetter(r) || r == '\'' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// ValidateAssertionTemporalWindow verifies that assertion `a` is active at `consensusTimeMS`
// whenever ValidFromMS or ValidToMS are committed and consensusTimeMS > 0.
func ValidateAssertionTemporalWindow(a core.CanonicalAssertion, consensusTimeMS int64) error {
	if consensusTimeMS <= 0 {
		return nil
	}
	if a.ValidFromMS > 0 && consensusTimeMS < a.ValidFromMS {
		return fmt.Errorf("render: assertion %s not yet valid at consensus time %d (validFromMs=%d)", a.ID, consensusTimeMS, a.ValidFromMS)
	}
	if a.ValidToMS > 0 && consensusTimeMS > a.ValidToMS {
		return fmt.Errorf("render: assertion %s expired at consensus time %d (validToMs=%d)", a.ID, consensusTimeMS, a.ValidToMS)
	}
	return nil
}
