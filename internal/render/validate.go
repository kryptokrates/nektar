package render

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/kryptokrates/nektar-core/core"
)

const (
	maxTransitionBytes   = 160
	maxHeadingTokenCount = 5
)

// allowedDiscourseConnectors is the closed, finite grammar of non-evidential discourse glue
// permitted in ModeSlotCompiled (optional trailing ':' or '.'). Any arbitrary natural-language
// clause outside this grammar (even if digit-free, e.g. "Alice transferred ownership to Bob")
// is deterministically rejected so zero unverified factual claims can ever enter slot_compiled output.
var allowedDiscourseConnectors = map[string]bool{
	"based on the verified record":      true,
	"from the committed law book":       true,
	"according to the verified record":  true,
	"verified premises":                 true,
	"verified facts":                    true,
	"verified record":                   true,
	"applicable facts":                  true,
	"applicable rules":                  true,
	"derived conclusion":                true,
	"formal verdict":                    true,
	"in addition":                       true,
	"furthermore":                       true,
	"moreover":                          true,
	"specifically":                      true,
	"therefore":                         true,
	"consequently":                      true,
	"accordingly":                       true,
	"summary":                           true,
	"conclusion":                        true,
	"details":                           true,
	"evidence":                          true,
	"findings":                          true,
	"finding":                           true,
	"section":                           true,
}

// allowedStructuralHeadingWords is the finite vocabulary of neutral structural nouns/adjectives
// permitted in 1..5 word section headings (e.g. "Device Preference", "Compliance Finding").
var allowedStructuralHeadingWords = map[string]bool{
	"device": true, "preference": true, "preferences": true, "verified": true, "record": true,
	"records": true, "fact": true, "facts": true, "law": true, "book": true, "policy": true,
	"policies": true, "compliance": true, "adjudication": true, "verdict": true, "output": true,
	"finding": true, "findings": true, "assessment": true, "authorization": true, "clearance": true,
	"financial": true, "limit": true, "limits": true, "role": true, "roles": true, "escrow": true,
	"settlement": true, "audit": true, "summary": true, "section": true, "conclusion": true,
	"details": true, "evidence": true, "obligation": true, "obligations": true, "prohibition": true,
	"prohibitions": true, "permission": true, "permissions": true, "temporal": true, "status": true,
	"report": true, "decision": true, "rule": true, "rules": true, "governance": true,
	"risk": true, "profile": true, "identity": true, "scope": true, "overview": true, "and": true, "of": true,
}

// ValidateTransitionText enforces the closed finite discourse-connector & structural-heading grammar
// on untrusted LLM discourse glue (zero digits, zero brackets, zero negations, zero open-ended prose claims).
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
	normPhrase := strings.ToLower(strings.TrimSpace(strings.TrimRight(clean, ":.")))
	if allowedDiscourseConnectors[normPhrase] {
		return nil
	}
	words := splitWordsLower(clean)
	if len(words) == 0 || len(words) > maxHeadingTokenCount {
		return fmt.Errorf("render: transition %q rejected by closed discourse-connector grammar (allowed connectors include \"Based on the verified record:\", \"From the committed law book:\", \"Therefore:\")", clean)
	}
	for _, w := range words {
		if !allowedStructuralHeadingWords[w] {
			return fmt.Errorf("render: transition token %q outside closed discourse/heading vocabulary (allowed headings use 1-5 neutral words like \"Compliance Finding\", \"Verified Record\", \"Policy Summary\", or connectors like \"Based on the verified record:\")", w)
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
