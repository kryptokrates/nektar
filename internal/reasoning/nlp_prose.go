package reasoning

import (
	"strings"
	"sync"
	"unicode"

	prose "github.com/tsawler/prose/v3"
)

var (
	proseModelOnce sync.Once
	proseModelInst *prose.Model

	proseFunctionWords = map[string]bool{
		"am": true, "auch": true, "auf": true, "bei": true, "das": true, "dem": true,
		"den": true, "der": true, "des": true, "die": true, "ein": true, "eine": true,
		"einem": true, "einen": true, "einer": true, "es": true, "für": true, "im": true,
		"ist": true, "mit": true, "oder": true, "sind": true, "über": true, "und": true,
		"unter": true, "von": true, "wer": true, "wie": true, "wo": true, "zu": true,
	}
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

// ExtractSalientEntities runs pure-Go POS tagging and 16-class NER via tsawler/prose/v3
// to separate concrete subject/object nouns and named entities from generic modifiers
// without relying on hand-maintained modifier wordlists.
func ExtractSalientEntities(text string) SalientTokens {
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
