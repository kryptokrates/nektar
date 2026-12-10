package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
)

// PurchaseProvenance describes the settled BSV market deal that imported a bought memory.
type PurchaseProvenance struct {
	SellerHandle string `json:"sellerHandle"`
	SellerPub    string `json:"sellerPub"`
	HubName      string `json:"hubName"`
	HubURL       string `json:"hubUrl"`
	PriceSats    uint64 `json:"priceSats"`
	DealTxID     string `json:"dealTxid"`
	PurchasedAt  int64  `json:"purchasedAt"`
	OfferTitle   string `json:"offerTitle"`
}

// PlaygroundToolTrace records one timed tool step executed during a Playground turn.
type PlaygroundToolTrace struct {
	Tool   string `json:"tool"`
	Ms     int64  `json:"ms"`
	Detail string `json:"detail"`
}

// PlaygroundRecalledFragment summarizes one memory fragment recalled for a Playground turn.
type PlaygroundRecalledFragment struct {
	Shard       string              `json:"shard"`
	Seq         int64               `json:"seq"`
	Text        string              `json:"text"`
	Origin      string              `json:"origin"`
	Purchase    *PurchaseProvenance `json:"purchase,omitempty"`
	Settled     bool                `json:"settled"`
	Branch      string              `json:"branch,omitempty"`
	Rev         int                 `json:"rev,omitempty"`
	Level       int                 `json:"level,omitempty"`
	AORGKind    core.AORGKind       `json:"aorgKind,omitempty"`
	MatchMode   string              `json:"matchMode,omitempty"`
	VectorScore float64             `json:"vectorScore,omitempty"`
}

// PlaygroundCitedSource extends memory.CitedSource with market purchase provenance for SEP-1865 popovers.
type PlaygroundCitedSource struct {
	memory.CitedSource
	Origin      string              `json:"origin,omitempty"`
	Purchase    *PurchaseProvenance `json:"purchase,omitempty"`
	BlockHeight int64               `json:"blockHeight,omitempty"`
	Branch      string              `json:"branch,omitempty"`
	Rev         int                 `json:"rev,omitempty"`
}

// PlaygroundMCPAppMeta points MCP App hosts to the inline SEP-1865 grounded-answer view.
type PlaygroundMCPAppMeta struct {
	ResourceURI string `json:"resourceUri"`
	MimeType    string `json:"mimeType"`
	ToolName    string `json:"toolName"`
}

// PlaygroundResult is the canonical structured response returned by `/v1/playground/ask`
// and question-mode MCP `groundedAnswer`.
type PlaygroundResult struct {
	OK                  bool                         `json:"ok"`
	Mode                string                       `json:"mode"`
	ModelLabel          string                       `json:"modelLabel"`
	McpApp              PlaygroundMCPAppMeta         `json:"mcpApp"`
	Question            string                       `json:"question"`
	Scope               string                       `json:"scope"`
	Grounded            bool                         `json:"grounded"`
	Verdict             string                       `json:"verdict"`
	Answer              string                       `json:"answer"`
	ProvenAnswer        string                       `json:"provenAnswer,omitempty"`
	ProvenVerifiedSpans []memory.VerifiedSpan        `json:"provenVerifiedSpans,omitempty"`
	Presentation        *PlaygroundPresentation      `json:"presentation,omitempty"`
	AppliedOutputRule   *PlaygroundCitedSource       `json:"appliedOutputRule,omitempty"`
	LinkedAnswer        string                       `json:"linkedAnswer,omitempty"`
	RefLinkedAnswer     string                       `json:"refLinkedAnswer,omitempty"`
	Footer              string                       `json:"footer,omitempty"`
	ReceiptToken        string                       `json:"receiptToken,omitempty"`
	VerifyURL           string                       `json:"verifyUrl,omitempty"`
	VerifiedSpans       []memory.VerifiedSpan        `json:"verifiedSpans,omitempty"`
	Sources             []PlaygroundCitedSource      `json:"sources,omitempty"`
	CitationsChecked    int                          `json:"citationsChecked,omitempty"`
	CitationsMined      int                          `json:"citationsMined,omitempty"`
	TruthNote           string                       `json:"truthNote"`
	DerivedVertex       *memory.RememberResult       `json:"derivedVertex,omitempty"`
	CallerClearance     *int                         `json:"callerClearance,omitempty"`
	AllowUnanchored     *bool                        `json:"allowUnanchored,omitempty"`
	HiddenByClearance   int                          `json:"hiddenByClearance,omitempty"`
	BlockedUnanchored   int                          `json:"blockedUnanchored,omitempty"`
	ProofMode           string                       `json:"proofMode,omitempty"`
	PinnedSnapshot      *bool                        `json:"pinnedSnapshot,omitempty"`
	SelectedMemories    []string                     `json:"selectedMemories,omitempty"`
	AsOfUnix            int64                        `json:"asOfUnix,omitempty"`
	ResolvedCommits     []PlaygroundResolvedCommit   `json:"resolvedCommits,omitempty"`
	RecalledFragments   []PlaygroundRecalledFragment `json:"recalledFragments"`
	ToolTrace           []PlaygroundToolTrace        `json:"toolTrace"`
}

// PlaygroundHistoryTurn carries one compact prior Q&A turn for multi-turn follow-up resolution.
type PlaygroundHistoryTurn struct {
	Question  string   `json:"question"`
	Answer    string   `json:"answer,omitempty"`
	CitedRefs []string `json:"citedRefs,omitempty"`
}

type playgroundGateOpts struct {
	callerClearance *int
	allowUnanchored *bool
	style           string // "natural" (default) | "exact"
	format          string // "auto" (default) | "exact" | "bullets" | "table" | "json"
	atCommit        string // optional historical commit SHA/prefix or anchor/<N> tag
	memories        []string
	asOfUnix        int64
	atCommits       map[string]string
	resolvedCommits []PlaygroundResolvedCommit
	history         []PlaygroundHistoryTurn
	openAIUpstream  string
	httpClient      *http.Client
}

type playgroundGateResult struct {
	hiddenByClearance int
	blockedUnanchored int
	traceSteps        []PlaygroundToolTrace
}

func defaultPlaygroundMCPApp() PlaygroundMCPAppMeta {
	return PlaygroundMCPAppMeta{
		ResourceURI: MCPAppGroundedAnswerURI,
		MimeType:    MCPAppMIMEType,
		ToolName:    "groundedAnswer",
	}
}

func normalizePlaygroundScope(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "mine":
		return "mine"
	case "bought":
		return "bought"
	default:
		return "all"
	}
}

func isInternalSkillShard(shard, text string) bool {
	sh := strings.ToLower(strings.TrimSpace(shard))
	if sh == "skills" || strings.HasPrefix(sh, "skills/") {
		return true
	}
	raw := strings.TrimSpace(text)
	return strings.Contains(raw, `"nektar-skill`) || strings.HasPrefix(strings.ToLower(raw), "[file:skills/")
}

func buildBoughtProvenanceMap(db *store.DB) map[string]*PurchaseProvenance {
	out := make(map[string]*PurchaseProvenance)
	if db == nil {
		return out
	}
	deals, err := db.ListDeals(200)
	if err != nil {
		return out
	}
	for _, d := range deals {
		if d.Role != "buyer" || d.Status != "settled" || strings.TrimSpace(d.Shard) == "" {
			continue
		}
		if _, exists := out[d.Shard]; exists {
			continue
		}
		handle := shortStr(d.CounterpartyPub, 14)
		if handle == "" {
			handle = "market-seller"
		}
		out[d.Shard] = &PurchaseProvenance{
			SellerHandle: handle,
			SellerPub:    d.CounterpartyPub,
			HubName:      "Connected Hub",
			HubURL:       "",
			PriceSats:    d.PriceSats,
			DealTxID:     d.PaymentTxID,
			PurchasedAt:  d.UpdatedAt,
			OfferTitle:   strings.ReplaceAll(d.Shard, "-", " "),
		}
	}
	return out
}

func fragmentOriginAndPurchase(shard, originTier string, boughtMap map[string]*PurchaseProvenance) (string, *PurchaseProvenance) {
	if p := boughtMap[shard]; p != nil {
		return "bought", p
	}
	low := strings.ToLower(strings.TrimSpace(shard))
	if originTier == "purchased" || strings.HasPrefix(low, "bought-") || strings.HasPrefix(low, "bought/") || strings.HasPrefix(low, "market-") {
		return "bought", nil
	}
	return "authored", nil
}

type playgroundScoredHit struct {
	item     memory.RecalledFragment
	lexScore int
	origIdx  int
}

func isSemanticMatchMode(mode string) bool {
	mm := strings.ToLower(mode)
	return strings.Contains(mm, "semantic") || strings.Contains(mm, "vector") || strings.Contains(mm, "hybrid")
}

func filterRankedPlaygroundLexHits(lexHits []playgroundScoredHit) []memory.RecalledFragment {
	sort.SliceStable(lexHits, func(i, j int) bool {
		if lexHits[i].lexScore != lexHits[j].lexScore {
			return lexHits[i].lexScore > lexHits[j].lexScore
		}
		return lexHits[i].origIdx < lexHits[j].origIdx
	})
	minKeep := max(1, (lexHits[0].lexScore+1)/2)
	filtered := make([]memory.RecalledFragment, 0, len(lexHits))
	for _, h := range lexHits {
		if len(filtered) > 0 && h.lexScore < minKeep {
			continue
		}
		filtered = append(filtered, h.item)
	}
	return filtered
}

func (tb *Toolbox) recallForPlayground(ctx context.Context, question, scope string, selectedMemories []string, gates playgroundGateOpts, allowSemanticOnly bool) ([]memory.RecalledFragment, map[string]*PurchaseProvenance, int64, error) {
	t0 := time.Now()
	cc := CallerContextFor(ctx, policy.Principal{})
	queryStr := strings.TrimSpace(question)
	rawItems, err := tb.recallRawItemsForPlayground(ctx, queryStr, selectedMemories, gates, cc)
	if err != nil {
		return nil, nil, max(int64(1), time.Since(t0).Milliseconds()), err
	}
	boughtMap := buildBoughtProvenanceMap(tb.mem.DB())
	queryTerms, shortTerms := extractPlaygroundQueryTermsAndShort(question)
	concreteNouns := extractPlaygroundConcreteNouns(question)

	const minPlaygroundHighConfNeuralCosine = 0.58
	hasNeural := tb.mem != nil && tb.mem.HasNeuralEmbedder()

	var lexHits []playgroundScoredHit
	var semanticHits []memory.RecalledFragment

	explicitOutputRules := false
	for _, m := range selectedMemories {
		if memory.IsOutputRuleShard(m) {
			explicitOutputRules = true
			break
		}
	}
	for i, item := range rawItems {
		if isInternalSkillShard(item.Shard, item.Text) || strings.TrimSpace(item.Text) == "" {
			continue
		}
		if memory.IsOutputRuleShard(item.Shard) && !explicitOutputRules {
			continue
		}
		origin, _ := fragmentOriginAndPurchase(item.Shard, item.OriginTier, boughtMap)
		if (scope == "bought" && origin != "bought") || (scope == "mine" && origin == "bought") {
			continue
		}
		if lexSc := scorePlaygroundFragmentLexical(queryTerms, shortTerms, concreteNouns, item); lexSc > 0 {
			lexHits = append(lexHits, playgroundScoredHit{item: item, lexScore: lexSc, origIdx: i})
			continue
		}
		if isSemanticMatchMode(item.MatchMode) {
			allowViaLLM := allowSemanticOnly && len(queryTerms) >= 2
			allowHighConfNeural := hasNeural && len(queryTerms) >= 1 && item.VectorScore >= minPlaygroundHighConfNeuralCosine
			if allowViaLLM || allowHighConfNeural {
				semanticHits = append(semanticHits, item)
			}
		}
	}

	if len(lexHits) > 0 {
		return filterRankedPlaygroundLexHits(lexHits), boughtMap, max(int64(1), time.Since(t0).Milliseconds()), nil
	}
	if len(semanticHits) > 0 {
		sort.SliceStable(semanticHits, func(i, j int) bool {
			if semanticHits[i].VectorScore != semanticHits[j].VectorScore {
				return semanticHits[i].VectorScore > semanticHits[j].VectorScore
			}
			return semanticHits[i].Score > semanticHits[j].Score
		})
		return semanticHits[:min(len(semanticHits), 3)], boughtMap, max(int64(1), time.Since(t0).Milliseconds()), nil
	}
	return nil, boughtMap, max(int64(1), time.Since(t0).Milliseconds()), nil
}

var playgroundStopwords = map[string]bool{
	"about": true, "after": true, "also": true, "and": true, "any": true, "are": true,
	"before": true, "been": true, "being": true, "both": true, "but": true, "can": true,
	"could": true, "did": true, "does": true, "done": true, "for": true, "from": true,
	"get": true, "give": true, "had": true, "has": true, "have": true, "her": true,
	"here": true, "him": true, "his": true, "how": true, "into": true, "its": true,
	"just": true, "know": true, "let": true, "like": true, "may": true, "memories": true,
	"memory": true, "more": true, "most": true, "not": true, "now": true, "off": true,
	"one": true, "only": true, "our": true, "out": true, "over": true, "please": true,
	"saved": true, "say": true, "see": true, "she": true, "should": true, "show": true,
	"some": true, "tell": true, "than": true, "that": true, "the": true, "their": true,
	"them": true, "then": true, "there": true, "these": true, "they": true, "this": true,
	"those": true, "through": true, "too": true, "under": true, "use": true, "very": true,
	"was": true, "were": true, "what": true, "when": true, "where": true, "which": true,
	"while": true, "who": true, "why": true, "will": true, "with": true, "would": true,
	"you": true, "your": true,
}

var playgroundShortStopwords = map[string]bool{
	"a": true, "am": true, "an": true, "as": true, "at": true, "be": true, "by": true,
	"do": true, "go": true, "he": true, "i": true, "if": true, "in": true, "is": true,
	"it": true, "me": true, "my": true, "no": true, "of": true, "ok": true, "on": true,
	"or": true, "so": true, "to": true, "up": true, "us": true, "we": true,
}

func extractPlaygroundQueryTermsAndShort(question string) (terms []string, shortTerms []string) {
	seen := make(map[string]bool)
	seenShort := make(map[string]bool)
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		tok := cur.String()
		cur.Reset()
		if len(tok) >= 3 || isAllDigits(tok) {
			if playgroundStopwords[tok] || seen[tok] {
				return
			}
			seen[tok] = true
			terms = append(terms, tok)
			return
		}
		if !playgroundShortStopwords[tok] && !seenShort[tok] {
			seenShort[tok] = true
			shortTerms = append(shortTerms, tok)
		}
	}
	for _, r := range strings.ToLower(question) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return terms, shortTerms
}

// extractPlaygroundConcreteNouns uses tsawler/prose/v3 POS+NER to identify the concrete
// subject/object nouns and entities in the question (e.g. "car" in "what is my favorite car?"),
// excluding generic playground stopwords, so matching only an adjective like "favorite" cannot
// surface an unrelated category note ("samsung is my favorite phone").
func extractPlaygroundConcreteNouns(question string) []string {
	sal := reasoning.ExtractSalientEntities(question)
	seen := make(map[string]bool)
	var out []string
	addTok := func(n string) {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" || seen[n] || playgroundStopwords[n] || playgroundShortStopwords[n] {
			return
		}
		if len(n) >= 2 || isAllDigits(n) {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, n := range sal.ConcreteNouns {
		addTok(n)
	}
	if qc := reasoning.ParseQuestionConstraint(question); qc.Recognized {
		if qc.TargetSubject != "" && !strings.EqualFold(qc.TargetSubject, "user") {
			for _, w := range strings.FieldsFunc(strings.ToLower(qc.TargetSubject), func(r rune) bool {
				return (r < 'a' || r > 'z') && (r < '0' || r > '9')
			}) {
				addTok(w)
			}
		}
	}
	return out
}

func scorePlaygroundFragmentLexical(terms, shortTerms, concreteNouns []string, item memory.RecalledFragment) int {
	haystack := strings.ToLower(item.Shard + " " + item.Path + " " + item.Text)
	if len(concreteNouns) > 0 {
		matchedConcrete := false
		for _, cn := range concreteNouns {
			if containsWordOrStem(haystack, cn) {
				matchedConcrete = true
				break
			}
		}
		if !matchedConcrete {
			return 0
		}
	}
	score := 0
	for _, tok := range terms {
		if containsWordOrStem(haystack, tok) {
			if isAllDigits(tok) {
				score += 3
			} else {
				score += 2
			}
		}
	}
	if len(terms) == 0 {
		for _, tok := range shortTerms {
			if containsWholeWord(haystack, tok) {
				score += 2
			}
		}
	}
	return score
}

type playgroundCandClaim struct {
	claim   reasoning.Claim
	score   int
	origIdx int
}

func appendFragmentCandidateClaims(cands []playgroundCandClaim, h memory.RecalledFragment, matchTerms []string, seenText map[string]bool) []playgroundCandClaim {
	if len(h.Claims) > 0 {
		for _, cl := range h.Claims {
			ct := strings.TrimSpace(cl.Text)
			if !cl.Active || ct == "" {
				continue
			}
			normKey := strings.ToLower(ct)
			if seenText[normKey] {
				continue
			}
			seenText[normKey] = true
			sel := reasoning.ClaimAt(cl.Index)
			cands = append(cands, playgroundCandClaim{
				claim: reasoning.Claim{
					Text:    ct,
					Literal: cl.Literal,
					Cites:   []reasoning.FragmentRef{{Shard: h.Shard, Seq: h.Seq, Claim: sel, ClaimHash: cl.ClaimHash}},
					Quotes:  []reasoning.QuoteCite{{Shard: h.Shard, Seq: h.Seq, Claim: sel, Quote: shortStr(ct, 220)}},
				},
				score:   overlapScoreTerms(matchTerms, ct),
				origIdx: len(cands),
			})
		}
		return cands
	}
	txt := strings.TrimSpace(h.Text)
	if txt == "" {
		return cands
	}
	normKey := strings.ToLower(txt)
	if seenText[normKey] {
		return cands
	}
	seenText[normKey] = true
	return append(cands, playgroundCandClaim{
		claim: reasoning.Claim{
			Text:   txt,
			Cites:  []reasoning.FragmentRef{{Shard: h.Shard, Seq: h.Seq}},
			Quotes: []reasoning.QuoteCite{{Shard: h.Shard, Seq: h.Seq, Quote: shortStr(txt, 220)}},
		},
		score:   overlapScoreTerms(matchTerms, txt),
		origIdx: len(cands),
	})
}

func buildPlaygroundClaimsFromFragments(question string, top []memory.RecalledFragment, overrideAnswer string) []reasoning.Claim {
	if strings.TrimSpace(overrideAnswer) != "" {
		return buildPerSentenceClaimsFromDraft(overrideAnswer, top)
	}
	const maxFocusedClaims = 3
	qTerms, shortTerms := extractPlaygroundQueryTermsAndShort(question)
	matchTerms := qTerms
	if len(matchTerms) == 0 {
		matchTerms = shortTerms
	}
	var cands []playgroundCandClaim
	seenText := make(map[string]bool)
	for _, h := range top {
		cands = appendFragmentCandidateClaims(cands, h, matchTerms, seenText)
	}
	if len(cands) == 0 {
		return nil
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].origIdx < cands[j].origIdx
	})
	bestScore := cands[0].score
	out := make([]reasoning.Claim, 0, min(len(cands), maxFocusedClaims))
	for _, c := range cands {
		if bestScore > 0 && c.score == 0 {
			break
		}
		if bestScore > 0 && len(out) > 0 && c.score*2 < bestScore {
			continue
		}
		out = append(out, c.claim)
		if len(out) >= maxFocusedClaims {
			break
		}
	}
	return out
}

func firstClauseQuote(srcText, draftAnswer string) string {
	srcLow := strings.ToLower(srcText)
	words := strings.Fields(draftAnswer)
	for n := min(len(words), 6); n >= 2; n-- {
		for i := 0; i+n <= len(words); i++ {
			cand := strings.Trim(strings.Join(words[i:i+n], " "), ".,;:!?\"'()[]{}")
			if len(cand) >= 6 && strings.Contains(srcLow, strings.ToLower(cand)) {
				return cand
			}
		}
	}
	return shortStr(strings.TrimSpace(srcText), 120)
}

func (tb *Toolbox) enrichPlaygroundSources(sources []memory.CitedSource, boughtMap map[string]*PurchaseProvenance) []PlaygroundCitedSource {
	out := make([]PlaygroundCitedSource, 0, len(sources))
	for _, src := range sources {
		origin, purch := fragmentOriginAndPurchase(src.Shard, "", boughtMap)
		branch := "main"
		if tb.mem != nil && tb.mem.DB() != nil {
			branch = readActiveBranchKV(tb.mem.DB(), src.Shard)
		}
		out = append(out, PlaygroundCitedSource{
			CitedSource: src,
			Origin:      origin,
			Purchase:    purch,
			Branch:      branch,
			Rev:         max(1, src.HistoryCount),
		})
	}
	return out
}

func applyPlaygroundGates(items []memory.RecalledFragment, gates playgroundGateOpts) ([]memory.RecalledFragment, playgroundGateResult) {
	if gates.callerClearance == nil && gates.allowUnanchored == nil {
		return items, playgroundGateResult{}
	}
	maxClearance := 100
	if gates.callerClearance != nil {
		maxClearance = *gates.callerClearance
	}
	allowDrafts := true
	if gates.allowUnanchored != nil {
		allowDrafts = *gates.allowUnanchored
	}
	kept := make([]memory.RecalledFragment, 0, len(items))
	var gr playgroundGateResult
	for _, item := range items {
		if gates.callerClearance != nil && item.Level > maxClearance {
			gr.hiddenByClearance++
			continue
		}
		isAnchored := item.AnchorState == "mined" || item.AnchorState == "broadcast"
		if !allowDrafts && !isAnchored {
			gr.blockedUnanchored++
			continue
		}
		kept = append(kept, item)
	}
	if gr.hiddenByClearance > 0 {
		gr.traceSteps = append(gr.traceSteps, PlaygroundToolTrace{
			Tool:   "clearance-gate",
			Ms:     1,
			Detail: fmt.Sprintf("%d fragment(s) hidden above L%d clearance", gr.hiddenByClearance, maxClearance),
		})
	}
	if gr.blockedUnanchored > 0 {
		gr.traceSteps = append(gr.traceSteps, PlaygroundToolTrace{
			Tool:   "spv-gate",
			Ms:     1,
			Detail: fmt.Sprintf("%d unsealed draft(s) blocked before decrypt", gr.blockedUnanchored),
		})
	}
	return kept, gr
}

func buildPlaygroundRecalledList(db *store.DB, top []memory.RecalledFragment, boughtMap map[string]*PurchaseProvenance) []PlaygroundRecalledFragment {
	out := make([]PlaygroundRecalledFragment, 0, len(top))
	for _, h := range top {
		origin, purch := fragmentOriginAndPurchase(h.Shard, h.OriginTier, boughtMap)
		branch := "main"
		if db != nil {
			branch = readActiveBranchKV(db, h.Shard)
		}
		out = append(out, PlaygroundRecalledFragment{
			Shard:       h.Shard,
			Seq:         h.Seq,
			Text:        h.Text,
			Origin:      origin,
			Purchase:    purch,
			Settled:     h.AnchorState == "mined" || h.AnchorState == "broadcast",
			Branch:      branch,
			Rev:         1,
			Level:       h.Level,
			AORGKind:    h.AORGKind,
			MatchMode:   h.MatchMode,
			VectorScore: h.VectorScore,
		})
	}
	return out
}

// RunPlaygroundLocal executes Recall -> GroundedAnswer -> VerifyReceipt using real local Nektar storage.
func (tb *Toolbox) RunPlaygroundLocal(ctx context.Context, question, scope, notebook string) (*PlaygroundResult, error) {
	return tb.RunPlaygroundLocalWithGates(ctx, question, scope, notebook, playgroundGateOpts{})
}

// RunPlaygroundLocalWithGates runs local Playground recall + Two-Layer grounding with optional
// clearance, SPV, output-rules (§14), deterministic formatters, and Epistemic-Drift-gated AI phrasing.
// Layer 1 (Receipt.Answer) always signs exact proven claims (GREEN verdict), while Layer 2
// (PlaygroundResult.Presentation) carries either a deterministic zero-drift projection or an
// AI-rephrased presentation verified claim-by-claim with keyed partial fallback.
func (tb *Toolbox) RunPlaygroundLocalWithGates(ctx context.Context, question, scope, notebook string, gates playgroundGateOpts) (*PlaygroundResult, error) {
	q := strings.TrimSpace(question)
	if q == "" {
		return nil, errors.New("question is required")
	}
	cleanScope := normalizePlaygroundScope(scope)
	selectedMemories := normalizePlaygroundMemories(notebook, gates.memories)
	allowDrafts := gates.allowUnanchored == nil || *gates.allowUnanchored
	var totalCandidates int
	if gates.asOfUnix > 0 {
		gates.resolvedCommits, gates.atCommits, totalCandidates = tb.ResolvePlaygroundCommitsAsOf(selectedMemories, gates.asOfUnix, allowDrafts)
	}
	snapshotStep := formatCommitSnapshotTrace(gates, totalCandidates)
	finalizeRes := func(r *PlaygroundResult) (*PlaygroundResult, error) {
		stampPlaygroundScopeMeta(r, selectedMemories, gates)
		return r, nil
	}

	activeRule := tb.resolveActiveOutputRule(ctx, gates)
	effStyle, effFormat, lockedByRule, ruleApplied := resolveEffectiveOutputMode(gates.style, gates.format, activeRule)
	var appliedRule *parsedOutputRule
	if ruleApplied {
		appliedRule = activeRule
	}

	var chatBackend *playgroundChatBackend
	if effStyle == "natural" && effFormat == "prose" {
		chatBackend = resolvePlaygroundChatBackend(ctx, gates.openAIUpstream)
	}
	rawHits, boughtMap, recallMs, err := tb.recallForPlayground(ctx, q, cleanScope, selectedMemories, gates, chatBackend != nil)
	if err != nil {
		return nil, err
	}
	hits, gateRes := applyPlaygroundGates(rawHits, gates)
	if snapshotStep != nil {
		gateRes.traceSteps = append([]PlaygroundToolTrace{*snapshotStep}, gateRes.traceSteps...)
	}
	if len(hits) == 0 {
		trace := []PlaygroundToolTrace{
			{Tool: "recall", Ms: recallMs, Detail: fmt.Sprintf("0 matching notes passed gates (scope: %s)", cleanScope)},
		}
		trace = append(trace, gateRes.traceSteps...)
		return finalizeRes(&PlaygroundResult{
			OK:                true,
			Mode:              "local",
			ModelLabel:        "Nektar Local Recall",
			McpApp:            defaultPlaygroundMCPApp(),
			Question:          q,
			Scope:             cleanScope,
			Grounded:          false,
			Verdict:           "ungrounded",
			Answer:            fmt.Sprintf("No readable note matched %q under current access settings. Under Nektar's grounding rules, no unverified answer or receipt was generated.", q),
			TruthNote:         reasoning.TruthNote,
			CallerClearance:   gates.callerClearance,
			AllowUnanchored:   gates.allowUnanchored,
			HiddenByClearance: gateRes.hiddenByClearance,
			BlockedUnanchored: gateRes.blockedUnanchored,
			RecalledFragments: []PlaygroundRecalledFragment{},
			ToolTrace:         trace,
		})
	}
	if excluded := 0; isExclusionFollowUpQuestion(q) && len(gates.history) > 0 {
		hits, excluded = filterHistoryExcludedFragments(hits, gates.history)
		if excluded > 0 {
			gateRes.traceSteps = append(gateRes.traceSteps, PlaygroundToolTrace{
				Tool:   "followup-gate",
				Ms:     1,
				Detail: fmt.Sprintf("Excluded %d already-cited note(s) from prior turn(s)", excluded),
			})
		}
		if len(hits) == 0 {
			trace := []PlaygroundToolTrace{
				{Tool: "recall", Ms: recallMs, Detail: fmt.Sprintf("%d candidate note(s) checked (scope: %s)", len(rawHits), cleanScope)},
			}
			trace = append(trace, gateRes.traceSteps...)
			return finalizeRes(&PlaygroundResult{
				OK:                true,
				Mode:              "local",
				ModelLabel:        "Follow-Up Gate (deterministic)",
				McpApp:            defaultPlaygroundMCPApp(),
				Question:          q,
				Scope:             cleanScope,
				Grounded:          false,
				Verdict:           "ungrounded",
				Answer:            fmt.Sprintf("Your saved notes don't contain any additional answer to %q beyond what was already cited. Under Nektar's honesty rules, no guess or receipt was issued.", q),
				TruthNote:         reasoning.TruthNote,
				CallerClearance:   gates.callerClearance,
				AllowUnanchored:   gates.allowUnanchored,
				HiddenByClearance: gateRes.hiddenByClearance,
				BlockedUnanchored: gateRes.blockedUnanchored,
				RecalledFragments: []PlaygroundRecalledFragment{},
				ToolTrace:         trace,
			})
		}
	}
	top := hits
	if len(top) > 3 {
		top = top[:3]
	}

	extraTrace := append([]PlaygroundToolTrace{}, gateRes.traceSteps...)
	if appliedRule != nil {
		lockNote := ""
		if lockedByRule {
			lockNote = " · mandatory lock"
		}
		extraTrace = append(extraTrace, PlaygroundToolTrace{
			Tool:   "output-rules",
			Ms:     1,
			Detail: fmt.Sprintf("Applied %s (format: %s%s)", appliedRule.RefString(), effFormat, lockNote),
		})
	}

	modelLabel := "Exact quotes (deterministic)"
	if effFormat != "prose" && effFormat != "exact" {
		modelLabel = fmt.Sprintf("Deterministic %s formatter", effFormat)
	}
	modeOut := "local"
	var provenClaims []reasoning.Claim
	var presGroups [][]reasoning.Claim
	paraphraseActive := false
	compiledActive := false

	assertEval := evaluatePlaygroundAssertionCandidates(q, top)
	if assertEval.PreLLMRefuse {
		trace := []PlaygroundToolTrace{
			{Tool: "recall", Ms: recallMs, Detail: fmt.Sprintf("%d candidate note(s) checked (scope: %s)", len(hits), cleanScope)},
		}
		trace = append(trace, extraTrace...)
		trace = append(trace, PlaygroundToolTrace{
			Tool:   "assertion-type-gate",
			Ms:     1,
			Detail: fmt.Sprintf("Rejected incompatible proposition (%s) pre-LLM", assertEval.RefuseReason),
		})
		return finalizeRes(&PlaygroundResult{
			OK:                true,
			Mode:              "local",
			ModelLabel:        "Assertion Type Gate (deterministic)",
			McpApp:            defaultPlaygroundMCPApp(),
			Question:          q,
			Scope:             cleanScope,
			Grounded:          false,
			Verdict:           "ungrounded",
			Answer:            fmt.Sprintf("Your saved notes don't contain an answer matching the requested entity or type for %q. Under Nektar's honesty rules, no guess or receipt was issued.", q),
			TruthNote:         reasoning.TruthNote,
			CallerClearance:   gates.callerClearance,
			AllowUnanchored:   gates.allowUnanchored,
			HiddenByClearance: gateRes.hiddenByClearance,
			BlockedUnanchored: gateRes.blockedUnanchored,
			RecalledFragments: buildPlaygroundRecalledList(tb.mem.DB(), top, boughtMap),
			ToolTrace:         trace,
		})
	}

	chatIn := twoLayerChatInput{
		question:    q,
		scope:       cleanScope,
		hitsCount:   len(hits),
		top:         top,
		boughtMap:   boughtMap,
		recallMs:    recallMs,
		gates:       gates,
		gateRes:     gateRes,
		chatBackend: chatBackend,
		appliedRule: appliedRule,
		extraTrace:  extraTrace,
	}
	earlyRes, synthStep := tb.dispatchPlaygroundCompilerOrSynthesis(ctx, chatIn, effStyle, effFormat, assertEval)
	if earlyRes != nil {
		return finalizeRes(earlyRes)
	}
	if synthStep.modelLabel != "" {
		modelLabel = synthStep.modelLabel
	}
	if synthStep.modeOut != "" {
		modeOut = synthStep.modeOut
	}
	provenClaims = synthStep.provenClaims
	presGroups = synthStep.presGroups
	paraphraseActive = synthStep.paraphraseActive
	compiledActive = synthStep.compiledActive
	extraTrace = synthStep.extraTrace
	if len(provenClaims) == 0 && len(assertEval.Matched) > 0 && (assertEval.Constraint.Recognized || assertEval.UnstructuredCount == 0) {
		// In exact/table/bullets/json formats, restrict proven claims strictly to assertions satisfying QuestionConstraint.
		for _, m := range assertEval.Matched {
			provenClaims = append(provenClaims, m.Proven)
		}
	}

	res, err := tb.groundAndVerifyPlayground(ctx, playgroundGroundOpts{
		question:         q,
		scope:            cleanScope,
		mode:             modeOut,
		modelLabel:       modelLabel,
		provenClaims:     provenClaims,
		presGroups:       presGroups,
		paraphraseActive: paraphraseActive,
		compiledActive:   compiledActive,
		effFormat:        effFormat,
		atCommit:         gates.atCommit,
		atCommits:        gates.atCommits,
		asOfUnix:         gates.asOfUnix,
		appliedRule:      appliedRule,
		lockedByRule:     lockedByRule,
		allowDrafts:      allowDrafts,
		hitsCount:        len(hits),
		top:              top,
		boughtMap:        boughtMap,
		recallMs:         recallMs,
		extraTrace:       extraTrace,
	})
	if res != nil {
		res.CallerClearance = gates.callerClearance
		res.AllowUnanchored = gates.allowUnanchored
		res.HiddenByClearance = gateRes.hiddenByClearance
		res.BlockedUnanchored = gateRes.blockedUnanchored
		stampPlaygroundScopeMeta(res, selectedMemories, gates)
	}
	return res, err
}

type twoLayerChatInput struct {
	question    string
	scope       string
	hitsCount   int
	top         []memory.RecalledFragment
	boughtMap   map[string]*PurchaseProvenance
	recallMs    int64
	gates       playgroundGateOpts
	gateRes     playgroundGateResult
	chatBackend *playgroundChatBackend
	appliedRule *parsedOutputRule
	extraTrace  []PlaygroundToolTrace
}

type twoLayerChatOutcome struct {
	modelLabel       string
	modeOut          string
	provenClaims     []reasoning.Claim
	presGroups       [][]reasoning.Claim
	paraphraseActive bool
	compiledActive   bool
	extraTrace       []PlaygroundToolTrace
}

func (tb *Toolbox) dispatchPlaygroundCompilerOrSynthesis(
	ctx context.Context,
	in twoLayerChatInput,
	effStyle, effFormat string,
	assertEval assertionGateEvaluation,
) (*PlaygroundResult, twoLayerChatOutcome) {
	useCompiler := effStyle == "natural" && effFormat == "prose" &&
		len(assertEval.Matched) > 0 && (assertEval.Constraint.Recognized || assertEval.UnstructuredCount == 0)
	if useCompiler {
		earlyRes, compStep, handled := tb.runAssertionCompilerPipeline(ctx, in, assertEval.Matched)
		if earlyRes != nil || handled {
			return earlyRes, compStep
		}
		return nil, twoLayerChatOutcome{extraTrace: in.extraTrace}
	}
	if in.chatBackend != nil {
		return tb.runTwoLayerChatSynthesis(ctx, in)
	}
	return nil, twoLayerChatOutcome{extraTrace: in.extraTrace}
}

func (tb *Toolbox) buildUngroundedChatRefusal(in twoLayerChatInput, mode, answer string, recalled []PlaygroundRecalledFragment, step PlaygroundToolTrace) *PlaygroundResult {
	trace := []PlaygroundToolTrace{
		{Tool: "recall", Ms: in.recallMs, Detail: fmt.Sprintf("%d candidate note(s) checked (scope: %s)", in.hitsCount, in.scope)},
	}
	trace = append(trace, in.extraTrace...)
	trace = append(trace, step)
	return &PlaygroundResult{
		OK:                true,
		Mode:              mode,
		ModelLabel:        in.chatBackend.Label,
		McpApp:            defaultPlaygroundMCPApp(),
		Question:          in.question,
		Scope:             in.scope,
		Grounded:          false,
		Verdict:           "ungrounded",
		Answer:            answer,
		TruthNote:         reasoning.TruthNote,
		CallerClearance:   in.gates.callerClearance,
		AllowUnanchored:   in.gates.allowUnanchored,
		HiddenByClearance: in.gateRes.hiddenByClearance,
		BlockedUnanchored: in.gateRes.blockedUnanchored,
		RecalledFragments: recalled,
		ToolTrace:         trace,
	}
}

func (tb *Toolbox) runTwoLayerChatSynthesis(ctx context.Context, in twoLayerChatInput) (*PlaygroundResult, twoLayerChatOutcome) {
	out := twoLayerChatOutcome{extraTrace: in.extraTrace}
	tLLM := time.Now()
	synth, sErr := tb.synthesizeGroundedClaims(ctx, in.gates.httpClient, in.chatBackend, in.question, in.top, in.appliedRule, in.gates.history)
	llmMs := max(int64(1), time.Since(tLLM).Milliseconds())

	if sErr != nil {
		if !hasLexicalPlaygroundMatch(in.question, in.top) {
			ans := fmt.Sprintf("Could not verify a match for %q because %s returned an error (%s). Try asking with a more specific keyword or switch to exact quotes.", in.question, in.chatBackend.Label, shortStr(sErr.Error(), 120))
			return tb.buildUngroundedChatRefusal(in, "local", ans, []PlaygroundRecalledFragment{}, PlaygroundToolTrace{
				Tool:   in.chatBackend.Label,
				Ms:     llmMs,
				Detail: "Chat synthesis failed on semantic-only recall (" + shortStr(sErr.Error(), 120) + ") — refusing instead of guessing",
			}), out
		}
		out.extraTrace = append(out.extraTrace, PlaygroundToolTrace{
			Tool:   in.chatBackend.Label,
			Ms:     llmMs,
			Detail: "Chat synthesis unavailable (" + shortStr(sErr.Error(), 100) + ") — using exact note quotes",
		})
		return nil, out
	}
	if synth == nil {
		return nil, out
	}
	if synth.ExplicitlyUngrounded {
		ans := fmt.Sprintf("Your saved notes don't contain an answer to %q. Under Nektar's honesty rules, no guess or receipt was issued.", in.question)
		return tb.buildUngroundedChatRefusal(in, "live-llm", ans, buildPlaygroundRecalledList(tb.mem.DB(), in.top, in.boughtMap), PlaygroundToolTrace{
			Tool:   in.chatBackend.Label,
			Ms:     llmMs,
			Detail: "Notes did not answer question (honest refusal)",
		}), out
	}
	if len(synth.Pairs) == 0 {
		return nil, out
	}

	kr := tb.resolveTwoLayerKeyedClaims(ctx, in.question, in.top, synth.Pairs, in.appliedRule)
	switch {
	case len(kr.provenClaims) > 0:
		out.provenClaims = kr.provenClaims
		out.presGroups = kr.presGroups
		out.paraphraseActive = kr.anyParaphrased
		if out.paraphraseActive {
			out.modelLabel = in.chatBackend.Label
			out.modeOut = "live-llm"
			detail := fmt.Sprintf("Verified %d rephrased claim(s) via Epistemic-Drift Gate", kr.paraphrasedCount)
			if kr.nliVerifiedCount > 0 {
				detail += fmt.Sprintf(" + NLI (%s)", kr.nliModel)
			}
			if kr.fallbackCount > 0 {
				detail += fmt.Sprintf(" (%d drifted claim(s) replaced in-place with exact quote)", kr.fallbackCount)
			}
			out.extraTrace = append(out.extraTrace, PlaygroundToolTrace{Tool: in.chatBackend.Label, Ms: llmMs, Detail: detail})
		} else {
			out.modelLabel = "Exact quotes (drift-gate fallback)"
			out.extraTrace = append(out.extraTrace, PlaygroundToolTrace{
				Tool:   "drift-gate",
				Ms:     llmMs,
				Detail: fmt.Sprintf("Rejected drifted phrasing from %s — substituted exact proven claim(s)", in.chatBackend.Label),
			})
		}
	case kr.substitutionRejected || !hasLexicalPlaygroundMatch(in.question, in.top):
		ans := fmt.Sprintf("Recalled memories did not support a verifiable grounded answer for %q. Under Nektar's honesty rules, no receipt was issued.", in.question)
		detail := "Rejected unverified synthesis with 0 lexical matches — refusing"
		if kr.nliRejectedCount > 0 {
			detail = fmt.Sprintf("NLI (%s) rejected unsupported/contradictory synthesis — refusing", kr.nliModel)
		} else if kr.substitutionRejected {
			detail = "Rejected entity/category substitution in synthesis — refusing"
		}
		return tb.buildUngroundedChatRefusal(in, "live-llm", ans, buildPlaygroundRecalledList(tb.mem.DB(), in.top, in.boughtMap), PlaygroundToolTrace{
			Tool:   "drift-gate",
			Ms:     llmMs,
			Detail: detail,
		}), out
	default:
		out.modelLabel = "Exact quotes (drift-gate fallback)"
		out.extraTrace = append(out.extraTrace, PlaygroundToolTrace{
			Tool:   "drift-gate",
			Ms:     llmMs,
			Detail: fmt.Sprintf("All %d candidate sentence(s) failed drift/rule gate — using exact note quotes", len(synth.Pairs)),
		})
	}
	return nil, out
}

func hasLexicalPlaygroundMatch(question string, top []memory.RecalledFragment) bool {
	qTerms, shortTerms := extractPlaygroundQueryTermsAndShort(question)
	concreteNouns := extractPlaygroundConcreteNouns(question)
	for _, h := range top {
		if scorePlaygroundFragmentLexical(qTerms, shortTerms, concreteNouns, h) > 0 {
			return true
		}
	}
	return false
}

type keyedTwoLayerResolution struct {
	provenClaims         []reasoning.Claim
	presGroups           [][]reasoning.Claim
	anyParaphrased       bool
	paraphrasedCount     int
	fallbackCount        int
	substitutionRejected bool
	nliVerifiedCount     int
	nliRejectedCount     int
	nliModel             string
}

func verifySynthesizedPairAgainstFragment(pair synthesizedClaimPair) (synthesizedClaimPair, bool) {
	if !pair.Mapped || strings.TrimSpace(pair.Candidate.Text) == "" || strings.TrimSpace(pair.Proven.Text) == "" {
		return pair, false
	}
	rep, err := reasoning.Ground([]reasoning.Claim{pair.Candidate}, func(_ reasoning.FragmentRef) (bool, string) {
		return true, pair.Proven.Text
	}, "remove", nil)
	if err == nil && rep != nil && len(rep.Kept) > 0 {
		return pair, true
	}
	// If the note contains multiple sentences (atomic claims) and the LLM combined facts from two
	// sentences within the SAME single note, verify against the whole note text and upgrade Layer 1
	// to sign the full note text so every premise used in the paraphrase is signed verbatim.
	if len(pair.Fragment.Claims) > 1 {
		wholeTxt := strings.TrimSpace(pair.Fragment.Text)
		if wholeTxt != "" && wholeTxt != pair.Proven.Text {
			wholeRef := reasoning.FragmentRef{Shard: pair.Fragment.Shard, Seq: pair.Fragment.Seq}
			wholeCand := reasoning.Claim{
				Text:   pair.Candidate.Text,
				Cites:  []reasoning.FragmentRef{wholeRef},
				Quotes: []reasoning.QuoteCite{{Shard: pair.Fragment.Shard, Seq: pair.Fragment.Seq, Quote: resolveVerifiedQuoteExcerpt("", wholeTxt, pair.Candidate.Text)}},
			}
			rep2, err2 := reasoning.Ground([]reasoning.Claim{wholeCand}, func(_ reasoning.FragmentRef) (bool, string) {
				return true, wholeTxt
			}, "remove", nil)
			if err2 == nil && rep2 != nil && len(rep2.Kept) > 0 {
				pair.Key = provenClaimKey{
					Shard:    strings.ToLower(strings.TrimSpace(pair.Fragment.Shard)),
					Seq:      pair.Fragment.Seq,
					ClaimIdx: -1,
				}
				pair.Candidate = wholeCand
				pair.Proven = reasoning.Claim{
					Text:   wholeTxt,
					Cites:  []reasoning.FragmentRef{wholeRef},
					Quotes: []reasoning.QuoteCite{{Shard: pair.Fragment.Shard, Seq: pair.Fragment.Seq, Quote: shortStr(wholeTxt, 220)}},
				}
				return pair, true
			}
		}
	}
	return pair, false
}

// resolveTwoLayerKeyedClaims enforces the Tier 1 Epistemic-Drift Gate (prose/v3 POS+NER) and
// Tier 2 neural NLI entailment gate per candidate sentence, grouping results by canonical
// claimKey (shard#seq#claimIdx) so partial fallback substitutes ONLY drifted claims in-place
// while entity/category substitutions fail closed with zero off-topic fallback.
func (tb *Toolbox) resolveTwoLayerKeyedClaims(
	ctx context.Context,
	question string,
	_ []memory.RecalledFragment,
	pairs []synthesizedClaimPair,
	rule *parsedOutputRule,
) keyedTwoLayerResolution {
	type keyedSlot struct {
		proven               reasoning.Claim
		fragment             memory.RecalledFragment
		accepted             []reasoning.Claim
		seenLower            map[string]bool
		hadRejected          bool
		substitutionRejected bool
	}
	var order []provenClaimKey
	slots := make(map[provenClaimKey]*keyedSlot, len(pairs))
	var out keyedTwoLayerResolution
	nliMgr := tb.NLIManager()
	qTerms, shortTerms := extractPlaygroundQueryTermsAndShort(question)
	concreteNouns := extractPlaygroundConcreteNouns(question)

	for _, rawPair := range pairs {
		if !rawPair.Mapped {
			continue
		}
		pair, ok := verifySynthesizedPairAgainstFragment(rawPair)
		isSub := reasoning.HasQuestionEntitySubstitution(question, rawPair.Candidate.Text, rawPair.Proven.Text)
		if isSub {
			ok = false
		}
		if ok && nliMgr != nil && nliMgr.Ready() && !strings.EqualFold(strings.TrimSpace(pair.Candidate.Text), strings.TrimSpace(pair.Proven.Text)) {
			entailed, evaluated, verdict, nErr := nliMgr.IsEntailed(ctx, pair.Proven.Text, pair.Candidate.Text)
			if nErr == nil && evaluated {
				if out.nliModel == "" {
					out.nliModel = verdict.Model
				}
				if entailed {
					out.nliVerifiedCount++
				} else {
					ok = false
					out.nliRejectedCount++
					// Only treat an NLI rejection as an unrecoverable off-topic substitution when the
					// underlying note itself did NOT lexically match the question's concrete nouns;
					// if the note genuinely answers the question, allow exact-quote fallback in-place.
					if (verdict.Label == "contradiction" || verdict.Entailment < 0.25) &&
						scorePlaygroundFragmentLexical(qTerms, shortTerms, concreteNouns, pair.Fragment) == 0 {
						isSub = true
					}
				}
			}
		}

		sl, exists := slots[pair.Key]
		if !exists {
			sl = &keyedSlot{
				proven:    pair.Proven,
				fragment:  pair.Fragment,
				seenLower: make(map[string]bool),
			}
			slots[pair.Key] = sl
			order = append(order, pair.Key)
		}
		if ok {
			low := strings.ToLower(strings.TrimSpace(pair.Candidate.Text))
			if low != "" && !sl.seenLower[low] {
				sl.seenLower[low] = true
				sl.accepted = append(sl.accepted, pair.Candidate)
			}
		} else {
			sl.hadRejected = true
			if isSub {
				sl.substitutionRejected = true
				out.substitutionRejected = true
			}
		}
	}

	var flatSentences []string

	for _, key := range order {
		sl := slots[key]
		if len(sl.accepted) > 0 {
			out.provenClaims = append(out.provenClaims, sl.proven)
			out.presGroups = append(out.presGroups, sl.accepted)
			for _, ac := range sl.accepted {
				flatSentences = append(flatSentences, strings.TrimSpace(ac.Text))
				if !strings.EqualFold(strings.TrimSpace(ac.Text), strings.TrimSpace(sl.proven.Text)) {
					out.anyParaphrased = true
				}
				out.paraphrasedCount++
			}
			continue
		}
		if sl.hadRejected && !sl.substitutionRejected && scorePlaygroundFragmentLexical(qTerms, shortTerms, concreteNouns, sl.fragment) > 0 {
			// Replace ONLY this drifted claim in-place with its exact proven atomic claim text.
			out.provenClaims = append(out.provenClaims, sl.proven)
			out.presGroups = append(out.presGroups, []reasoning.Claim{sl.proven})
			flatSentences = append(flatSentences, strings.TrimSpace(sl.proven.Text))
			out.fallbackCount++
		}
	}

	if len(out.provenClaims) == 0 {
		return keyedTwoLayerResolution{
			substitutionRejected: out.substitutionRejected,
			nliRejectedCount:     out.nliRejectedCount,
			nliModel:             out.nliModel,
		}
	}
	joined := strings.Join(flatSentences, " ")
	if !validatePresentationAgainstOutputRule(joined, len(flatSentences), rule) {
		return keyedTwoLayerResolution{}
	}
	return out
}

type playgroundGroundOpts struct {
	question         string
	scope            string
	mode             string
	modelLabel       string
	draftAnswer      string
	provenClaims     []reasoning.Claim
	presGroups       [][]reasoning.Claim
	paraphraseActive bool
	compiledActive   bool
	effFormat        string
	atCommit         string
	atCommits        map[string]string
	asOfUnix         int64
	appliedRule      *parsedOutputRule
	lockedByRule     bool
	allowDrafts      bool
	hitsCount        int
	top              []memory.RecalledFragment
	boughtMap        map[string]*PurchaseProvenance
	recallMs         int64
	extraTrace       []PlaygroundToolTrace
}

func resolveHistoricalAnchorHeight(ctx context.Context, svc *memory.Service, top []memory.RecalledFragment, atCommit string) int64 {
	if svc == nil || svc.DB() == nil || strings.TrimSpace(atCommit) == "" {
		return 0
	}
	var maxH int64
	seenShard := make(map[string]bool)
	for _, h := range top {
		if seenShard[h.Shard] {
			continue
		}
		seenShard[h.Shard] = true
		c, _, _, err := svc.RepoTree(ctx, h.Shard, "", strings.TrimSpace(atCommit))
		if err != nil || c == nil || c.AnchorN < 0 {
			continue
		}
		if anc, aErr := svc.DB().GetAnchor(h.Shard, c.AnchorN); aErr == nil && anc.BlockHeight > maxH {
			maxH = anc.BlockHeight
		}
	}
	return maxH
}

func formatPlaygroundRecallTraceDetail(hitsCount int, scope string, top []memory.RecalledFragment) string {
	var hasHybrid, hasSemantic, hasGraph, hasKeyword bool
	for _, h := range top {
		switch strings.ToLower(strings.TrimSpace(h.MatchMode)) {
		case "hybrid":
			hasHybrid = true
		case "semantic":
			hasSemantic = true
		case "graph":
			hasGraph = true
		case "keyword":
			hasKeyword = true
		}
	}
	modeTag := ""
	switch {
	case hasHybrid:
		modeTag = " · hybrid vector+keyword"
	case hasSemantic && hasKeyword:
		modeTag = " · semantic+keyword"
	case hasSemantic:
		modeTag = " · semantic vector"
	case hasGraph:
		modeTag = " · graph"
	case hasKeyword:
		modeTag = " · keyword"
	}
	return fmt.Sprintf("%d fragment(s) matched (scope: %s%s)", hitsCount, scope, modeTag)
}

func (tb *Toolbox) groundAndVerifyPlayground(ctx context.Context, opts playgroundGroundOpts) (*PlaygroundResult, error) {
	tGround := time.Now()
	baseClaims := opts.provenClaims
	if len(baseClaims) == 0 {
		baseClaims = buildPlaygroundClaimsFromFragments(opts.question, opts.top, opts.draftAnswer)
	}
	execClaims := make([]reasoning.Claim, len(baseClaims))
	copy(execClaims, baseClaims)
	if opts.appliedRule != nil && len(execClaims) > 0 {
		last := len(execClaims) - 1
		cites := make([]reasoning.FragmentRef, len(execClaims[last].Cites), len(execClaims[last].Cites)+1)
		copy(cites, execClaims[last].Cites)
		cites = append(cites, reasoning.FragmentRef{
			Shard: opts.appliedRule.Shard,
			Seq:   opts.appliedRule.Seq,
		})
		execClaims[last].Cites = cites
	}

	gaRes, err := tb.ExecGroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims:               execClaims,
		Mode:                 "remove",
		AllowUnanchoredDraft: opts.allowDrafts,
		AtCommit:             opts.atCommit,
		AtCommits:            opts.atCommits,
		RestrictAtCommits:    opts.asOfUnix > 0,
	})
	if err != nil {
		return nil, err
	}
	groundMs := max(int64(1), time.Since(tGround).Milliseconds())
	trace := []PlaygroundToolTrace{
		{Tool: "recall", Ms: opts.recallMs, Detail: formatPlaygroundRecallTraceDetail(opts.hitsCount, opts.scope, opts.top)},
	}
	trace = append(trace, opts.extraTrace...)

	if gaRes == nil || strings.TrimSpace(gaRes.ReceiptToken) == "" {
		return &PlaygroundResult{
			OK:                true,
			Mode:              opts.mode,
			ModelLabel:        opts.modelLabel,
			McpApp:            defaultPlaygroundMCPApp(),
			Question:          opts.question,
			Scope:             opts.scope,
			Grounded:          false,
			Verdict:           "ungrounded",
			Answer:            fmt.Sprintf("Recalled memories did not support a verifiable grounded answer for %q. Under Nektar's honesty rules, no receipt was issued.", opts.question),
			TruthNote:         reasoning.TruthNote,
			RecalledFragments: buildPlaygroundRecalledList(tb.mem.DB(), opts.top, opts.boughtMap),
			ToolTrace:         trace,
		}, nil
	}

	histHeight := resolveHistoricalAnchorHeight(ctx, tb.mem, opts.top, opts.atCommit)
	ver, _ := tb.mem.VerifyReceiptAtHeight(ctx, gaRes.ReceiptToken, histHeight)
	verdict := "amber"
	var verSpans []memory.VerifiedSpan
	var allCited []PlaygroundCitedSource
	mined := 0
	provenAnswer := strings.TrimSpace(gaRes.Answer)
	if ver != nil {
		if ver.Verdict != "" {
			verdict = ver.Verdict
		}
		verSpans = ver.VerifiedSpans
		allCited = tb.enrichPlaygroundSources(ver.Sources, opts.boughtMap)
		mined = ver.CitationsMined
		if ver.Receipt != nil && strings.TrimSpace(ver.Receipt.Answer) != "" {
			provenAnswer = ver.Receipt.Answer
		}
	}

	verifyURL := strings.TrimSpace(gaRes.VerifyURL)
	if verifyURL == "" {
		verifyURL = "/verify#" + url.PathEscape(gaRes.ReceiptToken)
	}
	rawAllSources := gaRes.Sources
	if ver != nil && len(ver.Sources) > 0 {
		rawAllSources = ver.Sources
	}
	if len(allCited) == 0 && len(rawAllSources) > 0 {
		allCited = tb.enrichPlaygroundSources(rawAllSources, opts.boughtMap)
	}

	// Separate factual sources from any cited output-rules formatting rule (§14) so factual source
	// counts never count formatting policy notes as domain facts.
	factualCited := make([]PlaygroundCitedSource, 0, len(allCited))
	factualIdxSet := make(map[int]bool, len(allCited))
	var appliedRuleSrc *PlaygroundCitedSource
	for i := range allCited {
		src := allCited[i]
		if src.Role == "output_rule" || memory.IsOutputRuleShard(src.Shard) {
			if src.Role == "" {
				src.Role = "output_rule"
			}
			if appliedRuleSrc == nil {
				cp := src
				appliedRuleSrc = &cp
			}
			continue
		}
		factualCited = append(factualCited, src)
		factualIdxSet[src.Index] = true
	}
	rawFactualSources := make([]memory.CitedSource, 0, len(rawAllSources))
	for _, s := range rawAllSources {
		if s.Role == "output_rule" || memory.IsOutputRuleShard(s.Shard) {
			continue
		}
		rawFactualSources = append(rawFactualSources, s)
	}

	checked := len(factualCited)
	if appliedRuleSrc != nil && appliedRuleSrc.Settled && mined > 0 {
		mined--
	}
	trace = append(trace, PlaygroundToolTrace{
		Tool:   "groundedAnswer",
		Ms:     groundMs,
		Detail: fmt.Sprintf("Signed %s… (%d cited)", shortStr(gaRes.ReceiptToken, 22), checked),
	})

	if len(verSpans) == 0 && len(gaRes.VerifiedSpans) > 0 {
		verSpans = gaRes.VerifiedSpans
	}
	provenSpans := make([]memory.VerifiedSpan, 0, len(verSpans))
	for _, sp := range verSpans {
		if len(factualIdxSet) == 0 || factualIdxSet[sp.SourceIndex] {
			provenSpans = append(provenSpans, sp)
		}
	}

	// Keep only the claims that passed ExecGroundedAnswer SPV/Cedar verification.
	var keptProven []reasoning.Claim
	var keptPres []reasoning.Claim
	if gaRes.Report != nil && len(gaRes.Report.Claims) == len(baseClaims) {
		for i, gc := range gaRes.Report.Claims {
			if !gc.Grounded {
				continue
			}
			keptProven = append(keptProven, baseClaims[i])
			if i < len(opts.presGroups) {
				keptPres = append(keptPres, opts.presGroups[i]...)
			}
		}
	} else {
		keptProven = baseClaims
		for _, grp := range opts.presGroups {
			keptPres = append(keptPres, grp...)
		}
	}

	pres := buildTwoLayerPresentation(twoLayerPresInput{
		opts:              opts,
		provenAnswer:      provenAnswer,
		provenSpans:       provenSpans,
		keptProven:        keptProven,
		keptPres:          keptPres,
		factualCited:      factualCited,
		rawFactualSources: rawFactualSources,
		verifyURL:         verifyURL,
	})

	footer := gaRes.Footer
	if footer == "" {
		footer = fmt.Sprintf("receipt: %s\nverify: %s", gaRes.ReceiptToken, verifyURL)
	}

	return &PlaygroundResult{
		OK:                  true,
		Mode:                opts.mode,
		ModelLabel:          opts.modelLabel,
		McpApp:              defaultPlaygroundMCPApp(),
		Question:            opts.question,
		Scope:               opts.scope,
		Grounded:            true,
		Verdict:             verdict,
		Answer:              pres.Text,
		ProvenAnswer:        provenAnswer,
		ProvenVerifiedSpans: provenSpans,
		Presentation:        pres,
		AppliedOutputRule:   appliedRuleSrc,
		LinkedAnswer:        pres.LinkedText,
		RefLinkedAnswer:     pres.RefLinkedText,
		Footer:              footer,
		ReceiptToken:        gaRes.ReceiptToken,
		VerifyURL:           verifyURL,
		VerifiedSpans:       pres.VerifiedSpans,
		Sources:             factualCited,
		CitationsChecked:    checked,
		CitationsMined:      mined,
		TruthNote:           reasoning.TruthNote,
		RecalledFragments:   buildPlaygroundRecalledList(tb.mem.DB(), opts.top, opts.boughtMap),
		ToolTrace:           trace,
	}, nil
}

type twoLayerPresInput struct {
	opts              playgroundGroundOpts
	provenAnswer      string
	provenSpans       []memory.VerifiedSpan
	keptProven        []reasoning.Claim
	keptPres          []reasoning.Claim
	factualCited      []PlaygroundCitedSource
	rawFactualSources []memory.CitedSource
	verifyURL         string
}

func buildTwoLayerPresentation(in twoLayerPresInput) *PlaygroundPresentation {
	if (in.opts.compiledActive || in.opts.paraphraseActive) && len(in.keptPres) > 0 {
		parts := make([]string, 0, len(in.keptPres))
		for _, c := range in.keptPres {
			if t := strings.TrimSpace(c.Text); t != "" {
				parts = append(parts, t)
			}
		}
		presText := strings.Join(parts, " ")
		presSpans := memory.ComputeVerifiedSpans(presText, in.keptPres, in.rawFactualSources, false)
		kind := "constrained_paraphrase"
		note := HonestyNoteParaphrase
		if in.opts.compiledActive {
			kind = "compiled_assertion"
			note = HonestyNoteCompiler
		}
		return &PlaygroundPresentation{
			Kind:          kind,
			Format:        "prose",
			Text:          presText,
			LinkedText:    memory.BuildLinkedAnswerWithSources(presText, presSpans, in.rawFactualSources, in.verifyURL),
			RefLinkedText: memory.BuildReferenceLinkedAnswer(presText, presSpans, in.rawFactualSources, in.verifyURL),
			VerifiedSpans: presSpans,
			ModelLabel:    in.opts.modelLabel,
			HonestyNote:   note,
			OutputRuleRef: in.opts.appliedRule.RefString(),
			LockedByRule:  in.opts.lockedByRule,
		}
	}
	detFmt := normalizeOutputFormat(in.opts.effFormat)
	if detFmt == "auto" || detFmt == "prose" {
		detFmt = "exact"
	}
	presText := in.provenAnswer
	presSpans := in.provenSpans
	if detFmt != "exact" {
		presText = FormatDeterministicClaims(detFmt, in.keptProven, in.factualCited)
		presSpans = memory.ComputeVerifiedSpans(presText, nil, in.rawFactualSources, false)
	}
	return &PlaygroundPresentation{
		Kind:          "deterministic",
		Format:        detFmt,
		Text:          presText,
		LinkedText:    memory.BuildLinkedAnswerWithSources(presText, presSpans, in.rawFactualSources, in.verifyURL),
		RefLinkedText: memory.BuildReferenceLinkedAnswer(presText, presSpans, in.rawFactualSources, in.verifyURL),
		VerifiedSpans: presSpans,
		ModelLabel:    in.opts.modelLabel,
		HonestyNote:   HonestyNoteDeterministic,
		OutputRuleRef: in.opts.appliedRule.RefString(),
		LockedByRule:  in.opts.lockedByRule,
	}
}

func (a *App) handlePlaygroundAsk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Question        string                  `json:"question"`
		Mode            string                  `json:"mode"`
		Style           string                  `json:"style,omitempty"`
		Format          string                  `json:"format,omitempty"`
		Scope           string                  `json:"scope"`
		Notebook        string                  `json:"notebook"`
		Memories        []string                `json:"memories,omitempty"`
		AtCommit        string                  `json:"atCommit,omitempty"`
		AsOfUnix        int64                   `json:"asOfUnix,omitempty"`
		History         []PlaygroundHistoryTurn `json:"history,omitempty"`
		ClientLabel     string                  `json:"clientLabel"`
		CallerClearance *int                    `json:"callerClearance,omitempty"`
		AllowUnanchored *bool                   `json:"allowUnanchored,omitempty"`
		ProofMode       string                  `json:"proofMode,omitempty"`
		PinnedSnapshot  *bool                   `json:"pinnedSnapshot,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	q := strings.TrimSpace(in.Question)
	if q == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Please enter a question to test your memory."})
		return
	}
	mode := "auto"
	switch strings.ToLower(strings.TrimSpace(in.Mode)) {
	case "live-llm":
		mode = "live-llm"
	case "local":
		mode = "local"
	}
	style := strings.ToLower(strings.TrimSpace(in.Style))
	if style == "" && mode == "local" {
		style = "exact"
	}
	cleanScope := normalizePlaygroundScope(in.Scope)
	ctx := r.Context()
	if strings.TrimSpace(in.ClientLabel) != "" {
		ctx = WithCallerLabel(ctx, in.ClientLabel)
	}
	gates := playgroundGateOpts{
		callerClearance: in.CallerClearance,
		allowUnanchored: in.AllowUnanchored,
		style:           style,
		format:          strings.ToLower(strings.TrimSpace(in.Format)),
		atCommit:        strings.TrimSpace(in.AtCommit),
		memories:        in.Memories,
		asOfUnix:        in.AsOfUnix,
		history:         sanitizePlaygroundHistory(in.History),
		openAIUpstream:  a.cfg.OpenAIUpstream,
		httpClient:      a.httpClient,
	}

	if mode == "live-llm" {
		a.handlePlaygroundLiveLLM(ctx, w, playgroundLiveLLMReq{
			question:    q,
			scope:       cleanScope,
			notebook:    in.Notebook,
			clientLabel: in.ClientLabel,
			gates:       gates,
		})
		return
	}

	res, err := a.toolbox.RunPlaygroundLocalWithGates(ctx, q, cleanScope, in.Notebook, gates)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if res != nil {
		if strings.TrimSpace(in.ProofMode) != "" {
			res.ProofMode = strings.TrimSpace(in.ProofMode)
		}
		res.PinnedSnapshot = in.PinnedSnapshot
	}
	a.auditPlaygroundResult(in.ClientLabel, in.Notebook, gates, res)
	if res.Grounded && res.ReceiptToken != "" {
		a.recordTTFV()
		a.BroadcastDashboardEvent("grounded")
	}
	writeJSON(w, http.StatusOK, res)
}

type playgroundLiveLLMReq struct {
	question    string
	scope       string
	notebook    string
	clientLabel string
	gates       playgroundGateOpts
}

func (a *App) auditPlaygroundResult(clientLabel, notebook string, gates playgroundGateOpts, res *PlaygroundResult) {
	if res == nil {
		return
	}
	actor := firstNonEmpty(strings.TrimSpace(clientLabel), "Playground")
	callerClr := 100
	if gates.callerClearance != nil {
		callerClr = *gates.callerClearance
	}
	shard := firstNonEmpty(strings.TrimSpace(notebook), "all")
	var seq int64
	reqClr := 0
	if len(res.RecalledFragments) > 0 {
		shard = res.RecalledFragments[0].Shard
		seq = res.RecalledFragments[0].Seq
		reqClr = res.RecalledFragments[0].Level
	}
	outcome := "allowed"
	detail := fmt.Sprintf("%d fragment(s) recalled", len(res.RecalledFragments))
	if res.HiddenByClearance > 0 && len(res.RecalledFragments) == 0 {
		outcome = "blocked_clearance"
		detail = fmt.Sprintf("%d fragment(s) hidden above L%d", res.HiddenByClearance, callerClr)
	} else if res.BlockedUnanchored > 0 && len(res.RecalledFragments) == 0 {
		outcome = "blocked_spv"
		detail = fmt.Sprintf("%d unsealed draft(s) blocked", res.BlockedUnanchored)
	}
	a.recordAccessAudit(AccessAuditEntry{
		Actor:             actor,
		Action:            "groundedAnswer",
		Shard:             shard,
		Seq:               seq,
		CallerClearance:   callerClr,
		RequiredClearance: reqClr,
		Outcome:           outcome,
		SPVVerified:       res.Grounded && res.BlockedUnanchored == 0,
		Detail:            detail,
	})
	autoState := "q_accept"
	if !res.Grounded {
		autoState = "q_reject"
	}
	a.recordDecisionChain(DecisionChainEntry{
		Kind:           "ground",
		AutomatonState: autoState,
		Actor:          actor,
		Summary:        shortStr(res.Question, 96),
		PolicyHash:     a.buildGovernanceConfig().CombinedPolicyHash,
		ReceiptToken:   res.ReceiptToken,
		Shard:          shard,
	})
}

func (a *App) handlePlaygroundLiveLLM(ctx context.Context, w http.ResponseWriter, req playgroundLiveLLMReq) {
	q, scope, notebook, clientLabel, gates := req.question, req.scope, req.notebook, req.clientLabel, req.gates
	backend := resolvePlaygroundChatBackend(ctx, a.cfg.OpenAIUpstream)
	if backend == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "No chat model detected. Start a local Ollama/LM Studio chat model or set GEMINI_API_KEY, OPENAI_API_KEY, ANTHROPIC_API_KEY, or NEKTAR_LLM_URL.",
		})
		return
	}
	gates.style = "natural"
	gates.openAIUpstream = a.cfg.OpenAIUpstream
	gates.httpClient = a.httpClient
	res, err := a.toolbox.RunPlaygroundLocalWithGates(ctx, q, scope, notebook, gates)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	a.auditPlaygroundResult(clientLabel, notebook, gates, res)
	if res.Grounded && res.ReceiptToken != "" {
		a.recordTTFV()
		a.BroadcastDashboardEvent("grounded")
	}
	writeJSON(w, http.StatusOK, res)
}

func sanitizePlaygroundHistory(raw []PlaygroundHistoryTurn) []PlaygroundHistoryTurn {
	if len(raw) == 0 {
		return nil
	}
	if len(raw) > 4 {
		raw = raw[len(raw)-4:]
	}
	out := make([]PlaygroundHistoryTurn, 0, len(raw))
	for _, turn := range raw {
		q := shortStr(strings.TrimSpace(turn.Question), 240)
		a := shortStr(strings.TrimSpace(turn.Answer), 320)
		if q == "" && a == "" && len(turn.CitedRefs) == 0 {
			continue
		}
		refs := make([]string, 0, min(len(turn.CitedRefs), 8))
		for _, r := range turn.CitedRefs {
			if c := strings.ToLower(strings.TrimSpace(r)); c != "" {
				refs = append(refs, c)
				if len(refs) >= 8 {
					break
				}
			}
		}
		out = append(out, PlaygroundHistoryTurn{Question: q, Answer: a, CitedRefs: refs})
	}
	return out
}

func isExclusionFollowUpQuestion(question string) bool {
	low := " " + strings.ToLower(strings.TrimSpace(question)) + " "
	for _, cue := range []string{
		" who else", " anyone else", " anybody else", " what else", " anything else",
		" where else", " which other", " any other", " who other",
		" wer noch", " sonst noch", " was noch", " jemand anderes",
	} {
		if strings.Contains(low, cue) {
			return true
		}
	}
	return false
}

func filterHistoryExcludedFragments(items []memory.RecalledFragment, history []PlaygroundHistoryTurn) ([]memory.RecalledFragment, int) {
	excludedRefs := make(map[string]bool)
	excludedTexts := make(map[string]bool)
	for _, h := range history {
		for _, r := range h.CitedRefs {
			if c := strings.ToLower(strings.TrimSpace(r)); c != "" {
				excludedRefs[c] = true
			}
		}
		if ans := normalizeFollowUpCompareText(h.Answer); ans != "" {
			excludedTexts[ans] = true
		}
	}
	if len(excludedRefs) == 0 && len(excludedTexts) == 0 {
		return items, 0
	}
	kept := make([]memory.RecalledFragment, 0, len(items))
	excluded := 0
	for _, item := range items {
		ref := fmt.Sprintf("%s#%d", strings.ToLower(strings.TrimSpace(item.Shard)), item.Seq)
		normTxt := normalizeFollowUpCompareText(item.Text)
		if excludedRefs[ref] || (normTxt != "" && excludedTexts[normTxt]) {
			excluded++
			continue
		}
		kept = append(kept, item)
	}
	return kept, excluded
}

func normalizeFollowUpCompareText(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimRight(s, ".!?;:")
	return strings.Join(strings.Fields(s), " ")
}

func formatPlaygroundHistoryPrompt(history []PlaygroundHistoryTurn) string {
	if len(history) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Prior Conversation:\n")
	for i, h := range history {
		fmt.Fprintf(&b, "Turn %d User: %s\n", i+1, h.Question)
		if h.Answer != "" {
			if len(h.CitedRefs) > 0 {
				fmt.Fprintf(&b, "Turn %d Assistant (cited %s): %s\n", i+1, strings.Join(h.CitedRefs, ", "), h.Answer)
			} else {
				fmt.Fprintf(&b, "Turn %d Assistant: %s\n", i+1, h.Answer)
			}
		}
	}
	b.WriteString("\n")
	return b.String()
}
