//go:build !nektar_lite

package reasoning

import (
	"strings"
	"sync"

	prose "github.com/tsawler/prose/v3"
)

// LiteNLPBuild reports whether this binary was built without the embedded prose POS/NER model.
const LiteNLPBuild = false

var (
	proseModelOnce sync.Once
	proseModelInst *prose.Model
)

// sharedProseModel loads the embedded tsawler/prose/v3 POS+NER perceptron model exactly once
// per process so ExtractSalientEntities runs in <1ms instead of re-decoding gob weights per call.
func sharedProseModel() *prose.Model {
	proseModelOnce.Do(func() {
		doc, err := prose.NewDocument(
			"Nektar verifies grounded claims.",
			prose.WithSegmentation(false),
			prose.WithTokenization(true),
			prose.WithTagging(true),
			prose.WithExtraction(true),
		)
		if err == nil && doc != nil {
			proseModelInst = doc.Model
		}
	})
	return proseModelInst
}

// ExtractSalientEntities runs pure-Go POS tagging and 16-class NER via tsawler/prose/v3
// to separate concrete subject/object nouns and named entities from generic modifiers
// without relying on hand-maintained modifier wordlists.
func ExtractSalientEntities(text string) SalientTokens {
	nlpHeuristicCalls.Add(1)
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return SalientTokens{}
	}
	opts := []prose.DocOpt{
		prose.WithSegmentation(false),
		prose.WithTokenization(true),
		prose.WithTagging(true),
		prose.WithExtraction(true),
	}
	if m := sharedProseModel(); m != nil {
		opts = append(opts, prose.UsingModel(m))
	}
	doc, err := prose.NewDocument(trimmed, opts...)
	if err != nil || doc == nil {
		return fallbackSalientTokens(trimmed)
	}

	entityNorms := make(map[string]bool)
	for _, ent := range doc.Entities() {
		for _, tok := range contentTokens(ent.Text) {
			if tok != "" {
				entityNorms[tok] = true
			}
		}
	}

	var out SalientTokens
	seenConcrete := make(map[string]bool)
	seenProper := make(map[string]bool)
	seenMod := make(map[string]bool)

	for _, tok := range doc.Tokens() {
		norm := normalizeTaggedToken(tok.Text)
		if norm == "" {
			continue
		}
		tag := strings.ToUpper(strings.TrimSpace(tok.Tag))
		isProper := tag == "NNP" || tag == "NNPS" || entityNorms[norm]
		isNoun := isProper || tag == "NN" || tag == "NNS" || tag == "FW" || tag == "CD"
		isMod := !isNoun && (strings.HasPrefix(tag, "JJ") || strings.HasPrefix(tag, "RB"))

		// Skip short function words / question pronouns even if mis-tagged in lowercase fragments.
		if (quoteStopwords[norm] || proseFunctionWords[norm]) && !tokenHasDigit(norm) {
			isNoun = false
			isProper = false
		}
		if len(norm) < 2 && !tokenHasDigit(norm) {
			continue
		}

		tw := TaggedWord{
			Raw:            tok.Text,
			Norm:           norm,
			Tag:            tag,
			IsConcreteNoun: isNoun,
			IsProperNoun:   isProper,
			IsModifier:     isMod,
		}
		out.Words = append(out.Words, tw)
		if isNoun && !seenConcrete[norm] {
			seenConcrete[norm] = true
			out.ConcreteNouns = append(out.ConcreteNouns, norm)
		}
		if isProper && !seenProper[norm] {
			seenProper[norm] = true
			out.ProperNouns = append(out.ProperNouns, norm)
		}
		if isMod && !seenMod[norm] && !quoteStopwords[norm] {
			seenMod[norm] = true
			out.Modifiers = append(out.Modifiers, norm)
		}
	}
	return out
}
