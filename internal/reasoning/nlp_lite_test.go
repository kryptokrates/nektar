package reasoning

import "testing"

// The browser verifier's lite build (tag nektar_lite) omits the prose POS/NER model and relies on
// NLPHeuristicCalls to detect receipts whose grounding needed it. These tests pin that the counter
// fires on the real GroundWithProofs path for paraphrased claims and stays untouched for exact quotes,
// in BOTH builds (run with and without -tags nektar_lite).
func TestNLPHeuristicCounterCoversGroundingPath(t *testing.T) {
	const note = "Customer 4821 was approved for a 500 dollar refund under policy v2.3 after the outage."
	ref := FragmentRef{Shard: "default", Seq: 1}
	fetch := func(r FragmentRef) (bool, string, string) {
		if r == ref {
			return true, note, "hdp"
		}
		return false, "", ""
	}

	before := NLPHeuristicCalls()
	if _, err := GroundWithProofs([]Claim{{Text: note, Cites: []FragmentRef{ref}}}, fetch, "remove", nil); err != nil {
		t.Fatal(err)
	}
	if got := NLPHeuristicCalls(); got != before {
		t.Fatalf("exact-quote grounding must not invoke the NLP heuristic (calls %d -> %d)", before, got)
	}

	before = NLPHeuristicCalls()
	paraphrase := "Customer 4821 got an approved 500 dollar refund under policy v2.3."
	quoted := Claim{
		Text:   paraphrase,
		Cites:  []FragmentRef{ref},
		Quotes: []QuoteCite{{Quote: "Customer 4821 was approved for a 500 dollar refund under policy v2.3", Shard: ref.Shard, Seq: ref.Seq}},
	}
	if _, err := GroundWithProofs([]Claim{quoted}, fetch, "remove", nil); err != nil {
		t.Fatal(err)
	}
	if got := NLPHeuristicCalls(); got == before {
		t.Fatalf("paraphrase grounding must invoke the NLP heuristic so the lite verifier can defer (LiteNLPBuild=%v)", LiteNLPBuild)
	}
}
