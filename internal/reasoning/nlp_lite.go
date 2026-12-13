//go:build nektar_lite

package reasoning

import "strings"

// LiteNLPBuild reports whether this binary was built without the embedded prose POS/NER model.
const LiteNLPBuild = true

// ExtractSalientEntities in the lite build (browser verifier only) does NOT run the statistical
// POS/NER model. It increments the heuristic counter so callers can detect that a verdict depended on
// NLP salience and must be recomputed by the full build; the returned tokens are a placeholder and
// must never be used to emit a final verdict.
func ExtractSalientEntities(text string) SalientTokens {
	nlpHeuristicCalls.Add(1)
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return SalientTokens{}
	}
	return fallbackSalientTokens(trimmed)
}
