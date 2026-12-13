package reasoning

import (
	"strings"
	"sync/atomic"
	"unicode"
)

// nlpHeuristicCalls counts invocations of the statistical POS/NER salience heuristic
// (ExtractSalientEntities). The browser verifier ships a "lite" build (tag nektar_lite) without the
// embedded tsawler/prose model; it uses this counter to detect receipts whose grounding check needed
// the heuristic and then defers to the full build, so lite and full verdicts never diverge.
var nlpHeuristicCalls atomic.Uint64

// NLPHeuristicCalls returns how many times ExtractSalientEntities has run in this process.
func NLPHeuristicCalls() uint64 { return nlpHeuristicCalls.Load() }

var proseFunctionWords = map[string]bool{
	"am": true, "auch": true, "auf": true, "bei": true, "das": true, "dem": true,
	"den": true, "der": true, "des": true, "die": true, "ein": true, "eine": true,
	"einem": true, "einen": true, "einer": true, "es": true, "für": true, "im": true,
	"ist": true, "mit": true, "oder": true, "sind": true, "über": true, "und": true,
	"unter": true, "von": true, "wer": true, "wie": true, "wo": true, "zu": true,
}

// TaggedWord captures one normalized token with its grammatical role from tsawler/prose/v3.
type TaggedWord struct {
	Raw            string
	Norm           string
	Tag            string
	IsConcreteNoun bool
	IsProperNoun   bool
	IsModifier     bool
}

// SalientTokens summarizes the grammatical nouns, named entities, and modifiers extracted by prose/v3.
type SalientTokens struct {
	ConcreteNouns []string     // NN, NNS, NNP, NNPS, FW, CD, and NER entity tokens
	ProperNouns   []string     // NNP, NNPS, and NER entity tokens
	Modifiers     []string     // JJ, JJR, JJS, RB, RBR, RBS
	Words         []TaggedWord // ordered words with POS/NER annotations
}

func normalizeTaggedToken(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	s := strings.Trim(b.String(), "._-")
	return s
}

func fallbackSalientTokens(text string) SalientTokens {
	var out SalientTokens
	seen := make(map[string]bool)
	for _, tok := range contentTokens(text) {
		if seen[tok] {
			continue
		}
		seen[tok] = true
		out.ConcreteNouns = append(out.ConcreteNouns, tok)
		out.Words = append(out.Words, TaggedWord{
			Raw:            tok,
			Norm:           tok,
			Tag:            "NN",
			IsConcreteNoun: true,
		})
	}
	return out
}
