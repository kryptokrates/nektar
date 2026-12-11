package reasoning

import (
	"strings"
)

type deonticLevel int

const (
	deonticNone           deonticLevel = 0
	deonticPermission     deonticLevel = 1 // may, can, allowed, permitted, optional
	deonticRecommendation deonticLevel = 2 // should, ought, recommended, advised
	deonticObligation     deonticLevel = 3 // must, shall, required, mandatory, obligated, enforces
	deonticProhibition    deonticLevel = 4 // must not, never, prohibited, forbidden, cannot
)

type quantLevel int

const (
	quantNone      quantLevel = 0
	quantPartial   quantLevel = 1 // some, most, sometimes, occasionally, often, usually, partial, certain
	quantUniversal quantLevel = 2 // all, every, each, always, only, exclusively, entire
)

var (
	deonticProhibitionWords = map[string]bool{
		"never": true, "prohibited": true, "prohibits": true, "forbidden": true,
		"forbids": true, "cannot": true, "cant": true, "disallowed": true,
	}
	deonticObligationWords = map[string]bool{
		"must": true, "shall": true, "required": true, "requires": true, "require": true,
		"mandatory": true, "obligated": true, "enforce": true, "enforces": true, "enforced": true,
		"need": true, "needs": true,
	}
	deonticRecommendationWords = map[string]bool{
		"should": true, "ought": true, "recommended": true, "recommends": true, "advised": true,
	}
	deonticPermissionWords = map[string]bool{
		"may": true, "can": true, "allowed": true, "allows": true, "allow": true,
		"permitted": true, "permits": true, "optional": true,
	}

	universalQuantWords = map[string]bool{
		"all": true, "every": true, "each": true, "always": true,
		"only": true, "exclusively": true, "entire": true,
	}
	partialQuantWords = map[string]bool{
		"some": true, "most": true, "sometimes": true, "occasionally": true,
		"often": true, "usually": true, "partial": true, "certain": true, "several": true,
	}

	approxMarkerWords = map[string]bool{
		"about": true, "around": true, "approximately": true, "approx": true,
		"roughly": true, "nearly": true, "almost": true, "circa": true, "ca": true,
	}

	passiveAuxWords = map[string]bool{
		"is": true, "are": true, "was": true, "were": true,
		"be": true, "been": true, "being": true, "get": true, "gets": true, "got": true,
	}

	directionalVerbRoots = map[string]string{
		"owe": "owe", "owes": "owe", "owed": "owe", "owing": "owe",
		"pay": "pay", "pays": "pay", "paid": "pay", "paying": "pay",
		"send": "send", "sends": "send", "sent": "send", "sending": "send",
		"transfer": "transfer", "transfers": "transfer", "transferred": "transfer", "transferring": "transfer",
		"lend": "lend", "lends": "lend", "lent": "lend", "lending": "lend",
		"grant": "grant", "grants": "grant", "granted": "grant", "granting": "grant",
		"block": "block", "blocks": "block", "blocked": "block", "blocking": "block",
	}

	currencyOrUnitIgnore = map[string]bool{
		"usd": true, "eur": true, "chf": true, "gbp": true, "btc": true, "bsv": true,
		"sat": true, "sats": true, "dollar": true, "dollars": true, "cent": true, "cents": true,
	}
)

// checkEpistemicDrift enforces deterministic fail-closed guards against:
//  1. clause-aligned deontic modality softening/escalation (must != should != may),
//  2. universal vs. partial quantifier drift (all/always != some/sometimes),
//  3. directional subject-verb-object swaps (with active <-> passive voice normalization),
//  4. invented numeric hedging (15s != about 15s unless source itself is ~ / approx),
//  5. dropped hard logical exception guards (unless, except, only if, provided that, subject to)
//     plus temporal before/after inversions, and
//  6. grammatical concrete noun / named-entity substitution via tsawler/prose/v3 POS+NER
//     ("favorite phone" != "favorite car", "Postgres" != "MySQL", "$500 refund" != "$500 bonus").
func checkEpistemicDrift(claimText string, verifiedQuotes []string) bool {
	if !checkDeonticFidelity(claimText, verifiedQuotes) {
		return false
	}
	if !checkQuantifierFidelity(claimText, verifiedQuotes) {
		return false
	}
	if !checkDirectionalRelationOrder(claimText, verifiedQuotes) {
		return false
	}
	if !checkNoInventedNumericHedging(claimText, verifiedQuotes) {
		return false
	}
	if !checkExceptionClausesPreserved(claimText, verifiedQuotes) {
		return false
	}
	if !checkConcreteEntityPreservation(claimText, verifiedQuotes) {
		return false
	}
	return true
}

func splitSubClauses(s string) []string {
	low := strings.ToLower(s)
	for _, sep := range []string{
		";", ". ", "! ", "? ",
		", and ", " and ", ", but ", " but ", ", while ", " while ", ", whereas ", " whereas ", ", or ",
	} {
		low = strings.ReplaceAll(low, sep, "\n")
	}
	var out []string
	for part := range strings.SplitSeq(low, "\n") {
		p := strings.TrimSpace(part)
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 && strings.TrimSpace(low) != "" {
		out = append(out, strings.TrimSpace(low))
	}
	return out
}

func rawWordTokens(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
			cur = append(cur, r)
		case (r == '\'' || r == '’') && len(cur) > 0:
			// normalize contractions like mustn't -> mustnt, can't -> cant
		default:
			flush()
		}
	}
	flush()
	return out
}

type parsedClauseModality struct {
	level deonticLevel
	stems map[string]bool
}

func detectClauseModality(words []string) deonticLevel {
	lvl := deonticNone
	for i, w := range words {
		next := ""
		if i+1 < len(words) {
			next = words[i+1]
		}
		switch {
		case deonticProhibitionWords[w] || w == "mustnt" || w == "shallnt" ||
			((w == "must" || w == "shall" || w == "may" || w == "can" || w == "is" || w == "are") && next == "not") ||
			(w == "not" && (next == "allowed" || next == "permitted")):
			return deonticProhibition
		case deonticObligationWords[w]:
			if deonticObligation > lvl {
				lvl = deonticObligation
			}
		case deonticRecommendationWords[w]:
			if deonticRecommendation > lvl {
				lvl = deonticRecommendation
			}
		case deonticPermissionWords[w]:
			if deonticPermission > lvl {
				lvl = deonticPermission
			}
		}
	}
	return lvl
}

func clauseActionStems(words []string) map[string]bool {
	stems := make(map[string]bool)
	for _, w := range words {
		if len(w) < 3 || quoteStopwords[w] || paraphraseGlueWords[w] ||
			deonticProhibitionWords[w] || deonticObligationWords[w] ||
			deonticRecommendationWords[w] || deonticPermissionWords[w] ||
			universalQuantWords[w] || partialQuantWords[w] || passiveAuxWords[w] || w == "not" {
			continue
		}
		stems[stemToken(w)] = true
	}
	return stems
}

func parseSubClauseModalities(s string) []parsedClauseModality {
	clauses := splitSubClauses(s)
	out := make([]parsedClauseModality, 0, len(clauses))
	for _, cl := range clauses {
		words := rawWordTokens(cl)
		if len(words) == 0 {
			continue
		}
		out = append(out, parsedClauseModality{
			level: detectClauseModality(words),
			stems: clauseActionStems(words),
		})
	}
	return out
}

func bestAlignedQuoteModality(cc parsedClauseModality, quoteClauses []parsedClauseModality) (deonticLevel, bool) {
	bestIdx := -1
	bestOverlap := 0
	for i, qc := range quoteClauses {
		ov := 0
		for st := range cc.stems {
			if qc.stems[st] {
				ov++
			}
		}
		if ov > bestOverlap {
			bestOverlap = ov
			bestIdx = i
		}
	}
	if bestIdx < 0 || bestOverlap == 0 {
		return deonticNone, false
	}
	return quoteClauses[bestIdx].level, true
}

func modalityLevelsCompatible(qLvl, cLvl deonticLevel) bool {
	switch qLvl {
	case deonticProhibition:
		return cLvl == deonticProhibition
	case deonticObligation:
		return cLvl != deonticRecommendation && cLvl != deonticPermission && cLvl != deonticProhibition
	case deonticRecommendation, deonticPermission:
		return cLvl != deonticObligation && cLvl != deonticProhibition
	default:
		return cLvl != deonticProhibition
	}
}

func checkDeonticFidelity(claimText string, verifiedQuotes []string) bool {
	var quoteClauses []parsedClauseModality
	for _, q := range verifiedQuotes {
		quoteClauses = append(quoteClauses, parseSubClauseModalities(q)...)
	}
	if len(quoteClauses) == 0 {
		return true
	}
	for _, cc := range parseSubClauseModalities(claimText) {
		qLvl, ok := bestAlignedQuoteModality(cc, quoteClauses)
		if ok && !modalityLevelsCompatible(qLvl, cc.level) {
			return false
		}
	}
	return true
}

func extractQuantifierBindings(s string) map[string]quantLevel {
	out := make(map[string]quantLevel)
	for _, cl := range splitSubClauses(s) {
		words := rawWordTokens(cl)
		for i, w := range words {
			var ql quantLevel
			if universalQuantWords[w] {
				// Ignore "only if" / "only when" conditional guard markers (handled by exception guard).
				if w == "only" && i+1 < len(words) && (words[i+1] == "if" || words[i+1] == "when") {
					continue
				}
				ql = quantUniversal
			} else if partialQuantWords[w] {
				ql = quantPartial
			}
			if ql == quantNone {
				continue
			}
			bound := 0
			for j := i + 1; j < len(words) && bound < 3; j++ {
				nw := words[j]
				if len(nw) < 3 || quoteStopwords[nw] || paraphraseGlueWords[nw] || passiveAuxWords[nw] {
					continue
				}
				out[stemToken(nw)] = ql
				bound++
			}
		}
	}
	return out
}

func checkQuantifierFidelity(claimText string, verifiedQuotes []string) bool {
	quoteQuants := make(map[string]quantLevel)
	for _, q := range verifiedQuotes {
		for st, ql := range extractQuantifierBindings(q) {
			quoteQuants[st] = ql
		}
	}
	if len(quoteQuants) == 0 {
		return true
	}
	claimQuants := extractQuantifierBindings(claimText)
	for st, cql := range claimQuants {
		if qql, exists := quoteQuants[st]; exists && qql != cql {
			return false
		}
	}
	return true
}

type directedRelation struct {
	verb   string
	actor  string
	target string
}

func extractEntityTokens(words []string) []string {
	var out []string
	for _, w := range words {
		if len(w) < 2 || tokenHasDigit(w) || quoteStopwords[w] || paraphraseGlueWords[w] ||
			passiveAuxWords[w] || currencyOrUnitIgnore[w] || approxMarkerWords[w] ||
			deonticObligationWords[w] || deonticPermissionWords[w] || deonticRecommendationWords[w] ||
			universalQuantWords[w] || partialQuantWords[w] || w == "by" || w == "to" || w == "from" {
			continue
		}
		out = append(out, stemToken(w))
	}
	return out
}

func resolvePassiveRelation(words []string, verbIdx, auxIdx int, root string) (directedRelation, bool) {
	byIdx := -1
	for j := verbIdx + 1; j < len(words); j++ {
		if words[j] == "by" {
			byIdx = j
			break
		}
	}
	if byIdx <= verbIdx {
		return directedRelation{}, false
	}
	targets := extractEntityTokens(words[:auxIdx])
	actors := extractEntityTokens(words[byIdx+1:])
	if len(actors) == 0 || len(targets) == 0 {
		return directedRelation{}, false
	}
	actor := actors[0]
	target := targets[len(targets)-1]
	if actor == target {
		return directedRelation{}, false
	}
	return directedRelation{verb: root, actor: actor, target: target}, true
}

func resolveActiveRelation(words []string, verbIdx int, root string) (directedRelation, bool) {
	actors := extractEntityTokens(words[:verbIdx])
	targets := extractEntityTokens(words[verbIdx+1:])
	if len(actors) == 0 || len(targets) == 0 {
		return directedRelation{}, false
	}
	actor := actors[len(actors)-1]
	target := targets[0]
	if actor == target {
		return directedRelation{}, false
	}
	return directedRelation{verb: root, actor: actor, target: target}, true
}

func detectPassiveAuxIndex(words []string, verbIdx int) (int, bool) {
	for back := 1; back <= 2 && verbIdx-back >= 0; back++ {
		if passiveAuxWords[words[verbIdx-back]] {
			return verbIdx - back, true
		}
	}
	return verbIdx, false
}

func extractDirectedRelations(s string) []directedRelation {
	var rels []directedRelation
	for _, cl := range splitSubClauses(s) {
		words := rawWordTokens(cl)
		for i, w := range words {
			root, ok := directionalVerbRoots[w]
			if !ok {
				continue
			}
			if auxIdx, isPassive := detectPassiveAuxIndex(words, i); isPassive {
				if rel, rOK := resolvePassiveRelation(words, i, auxIdx, root); rOK {
					rels = append(rels, rel)
				}
				continue
			}
			if rel, rOK := resolveActiveRelation(words, i, root); rOK {
				rels = append(rels, rel)
			}
		}
	}
	return rels
}

func checkDirectionalRelationOrder(claimText string, verifiedQuotes []string) bool {
	var qRels []directedRelation
	for _, q := range verifiedQuotes {
		qRels = append(qRels, extractDirectedRelations(q)...)
	}
	if len(qRels) == 0 {
		return true
	}
	cRels := extractDirectedRelations(claimText)
	for _, cr := range cRels {
		for _, qr := range qRels {
			if cr.verb == qr.verb && cr.actor == qr.target && cr.target == qr.actor {
				// Direct subject <-> object role reversal detected!
				return false
			}
		}
	}
	return true
}

func normalizeDigitKey(tok string) string {
	var b strings.Builder
	for i := 0; i < len(tok); i++ {
		if tok[i] >= '0' && tok[i] <= '9' {
			b.WriteByte(tok[i])
		}
	}
	s := strings.TrimLeft(b.String(), "0")
	if s == "" && b.Len() > 0 {
		return "0"
	}
	return s
}

func isCurrencyOrSpaceRune(r rune) bool {
	return r == ' ' || r == '$' || r == '€' || r == '£'
}

func isNumChunkRune(r rune) bool {
	return (r >= '0' && r <= '9') || r == ',' || r == '.'
}

func collectTildeApproxKeys(low string, out map[string]bool) {
	runes := []rune(low)
	for i, r := range runes {
		if r != '~' {
			continue
		}
		j := i + 1
		for j < len(runes) && isCurrencyOrSpaceRune(runes[j]) {
			j++
		}
		start := j
		for j < len(runes) && isNumChunkRune(runes[j]) {
			j++
		}
		if j <= start {
			continue
		}
		rawChunk := string(runes[start:j])
		if k := normalizeDigitKey(strings.ReplaceAll(rawChunk, ",", "")); k != "" {
			out[k] = true
		}
		for part := range strings.FieldsFuncSeq(rawChunk, func(ch rune) bool { return ch == ',' || ch == '.' }) {
			if k := normalizeDigitKey(part); k != "" {
				out[k] = true
			}
		}
	}
}

func collectWordApproxKeys(low string, out map[string]bool) {
	words := rawWordTokens(strings.ReplaceAll(low, ",", ""))
	for i, w := range words {
		if !approxMarkerWords[w] {
			continue
		}
		for step := 1; step <= 2 && i+step < len(words); step++ {
			nw := words[i+step]
			if tokenHasDigit(nw) {
				if k := normalizeDigitKey(nw); k != "" {
					out[k] = true
				}
			}
		}
	}
}

func extractApproximateNumberKeys(raw string) map[string]bool {
	out := make(map[string]bool)
	low := strings.ToLower(raw)
	collectTildeApproxKeys(low, out)
	collectWordApproxKeys(low, out)
	return out
}

func extractAllNumberKeys(s string) map[string]bool {
	out := make(map[string]bool)
	collapsed := strings.ReplaceAll(strings.ToLower(s), ",", "")
	for _, w := range rawWordTokens(collapsed) {
		if tokenHasDigit(w) {
			if k := normalizeDigitKey(w); k != "" {
				out[k] = true
			}
		}
	}
	return out
}

func checkNoInventedNumericHedging(claimText string, verifiedQuotes []string) bool {
	claimApprox := extractApproximateNumberKeys(claimText)
	if len(claimApprox) == 0 {
		return true
	}
	quoteApprox := make(map[string]bool)
	quoteAllNums := make(map[string]bool)
	for _, q := range verifiedQuotes {
		for k := range extractApproximateNumberKeys(q) {
			quoteApprox[k] = true
		}
		for k := range extractAllNumberKeys(q) {
			quoteAllNums[k] = true
		}
	}
	for k := range claimApprox {
		// Reject whenever an exact number from the cited source is softened into an approximation.
		if quoteAllNums[k] && !quoteApprox[k] {
			return false
		}
	}
	return true
}

var hardGuardPhrases = []string{
	"only if ",
	"only when ",
	"provided that ",
	"subject to ",
	"contingent on ",
	"on condition that ",
	"except when ",
	"except if ",
	"unless ",
	"except ",
}

var claimConditionMarkers = map[string]bool{
	"unless": true, "except": true, "if": true, "when": true,
	"provided": true, "subject": true, "contingent": true, "condition": true, "without": true,
}

func extractGuardTailStems(tail string) []string {
	for _, stop := range []string{". ", ";"} {
		if sIdx := strings.Index(tail, stop); sIdx >= 0 {
			tail = tail[:sIdx]
		}
	}
	var guardStems []string
	for _, gw := range rawWordTokens(tail) {
		if len(gw) < 3 || quoteStopwords[gw] || passiveAuxWords[gw] {
			continue
		}
		guardStems = append(guardStems, stemToken(gw))
	}
	return guardStems
}

func quoteHardGuardsSatisfied(qLow string, cStems map[string]bool, hasCondMarker bool) bool {
	for _, gp := range hardGuardPhrases {
		idx := strings.Index(qLow, gp)
		if idx < 0 {
			continue
		}
		guardStems := extractGuardTailStems(qLow[idx+len(gp):])
		if len(guardStems) == 0 {
			continue
		}
		if !hasCondMarker {
			return false
		}
		matched := false
		for _, gs := range guardStems {
			if cStems[gs] {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func hasOppositeAnchorInClaim(cWords []string, opposite string, qAnchors map[string]bool) bool {
	for ci, cw := range cWords {
		if cw != opposite {
			continue
		}
		for step := 1; step <= 3 && ci+step < len(cWords); step++ {
			if qAnchors[stemToken(cWords[ci+step])] {
				return true
			}
		}
	}
	return false
}

func quoteTemporalOrderSatisfied(qLow, cLow string, cWords []string) bool {
	qWords := rawWordTokens(qLow)
	for i, qw := range qWords {
		if (qw != "before" && qw != "after") || i+1 >= len(qWords) {
			continue
		}
		opposite := "before"
		if qw == "before" {
			opposite = "after"
		}
		if !strings.Contains(cLow, " "+opposite+" ") {
			continue
		}
		qAnchors := make(map[string]bool, 3)
		for step := 1; step <= 3 && i+step < len(qWords); step++ {
			aw := qWords[i+step]
			if len(aw) >= 3 && !quoteStopwords[aw] {
				qAnchors[stemToken(aw)] = true
			}
		}
		if len(qAnchors) > 0 && hasOppositeAnchorInClaim(cWords, opposite, qAnchors) {
			return false
		}
	}
	return true
}

func checkExceptionClausesPreserved(claimText string, verifiedQuotes []string) bool {
	cLow := " " + strings.ToLower(claimText) + " "
	cWords := rawWordTokens(claimText)
	cStems := make(map[string]bool, len(cWords))
	hasCondMarker := false
	for _, w := range cWords {
		if claimConditionMarkers[w] {
			hasCondMarker = true
		}
		cStems[stemToken(w)] = true
	}
	for _, q := range verifiedQuotes {
		qLow := strings.ToLower(q)
		if !quoteHardGuardsSatisfied(qLow, cStems, hasCondMarker) {
			return false
		}
		if !quoteTemporalOrderSatisfied(qLow, cLow, cWords) {
			return false
		}
	}
	return true
}

var unitExpansionNouns = map[string]bool{
	"second": true, "seconds": true, "sec": true, "secs": true,
	"minute": true, "minutes": true, "min": true, "mins": true,
	"hour": true, "hours": true, "hr": true, "hrs": true,
	"millisecond": true, "milliseconds": true, "ms": true,
	"day": true, "days": true, "week": true, "weeks": true,
}

// checkConcreteEntityPreservation uses tsawler/prose/v3 POS tagging + NER to reject claims that
// substitute a new concrete noun or named entity ("car", "MySQL", "bonus") in place of a
// concrete noun or named entity dropped from the verified quote ("phone", "Postgres", "refund").
func checkConcreteEntityPreservation(claimText string, verifiedQuotes []string) bool {
	if len(verifiedQuotes) == 0 {
		return true
	}
	_, qSet, _ := quoteTokenSets(verifiedQuotes)
	if len(qSet) == 0 {
		return true
	}
	cToks := contentTokens(claimText)
	claimSet := make(map[string]bool, len(cToks)*2)
	for _, tok := range cToks {
		claimSet[tok] = true
		claimSet[stemToken(tok)] = true
	}

	claimSalient := ExtractSalientEntities(claimText)
	if len(claimSalient.Words) == 0 {
		return true
	}
	// Align claimSet with prose's normalized tokens (e.g. "$2,000" -> "2000") so comma-formatted
	// numbers and punctuated literals preserved verbatim are not falsely flagged as dropped.
	for _, w := range claimSalient.Words {
		claimSet[w.Norm] = true
		claimSet[stemToken(w.Norm)] = true
	}

	// Collect concrete nouns & entities from quotes (both preserved and dropped) plus their anchors.
	quoteConcreteSet := make(map[string]bool)
	droppedQuoteNouns := make(map[string]bool)
	quoteAfterAnchor := make(map[string]bool)  // anchor -> had a dropped concrete noun immediately after it
	quoteBeforeAnchor := make(map[string]bool) // anchor -> had a dropped concrete noun immediately before it
	for _, q := range verifiedQuotes {
		qSal := ExtractSalientEntities(q)
		for _, w := range qSal.Words {
			qSet[w.Norm] = true
			qSet[stemToken(w.Norm)] = true
		}
		for i, w := range qSal.Words {
			if !w.IsConcreteNoun || paraphraseGlueWords[w.Norm] || currencyOrUnitIgnore[w.Norm] {
				continue
			}
			quoteConcreteSet[w.Norm] = true
			quoteConcreteSet[stemToken(w.Norm)] = true
			if tokenMatchesSet(w.Norm, claimSet) || hyphenatedTokenMatchesSet(w.Norm, claimSet) {
				continue
			}
			droppedQuoteNouns[w.Norm] = true
			if i > 0 {
				prev := qSal.Words[i-1].Norm
				if len(prev) >= 2 && !quoteStopwords[prev] {
					quoteAfterAnchor[stemToken(prev)] = true
				}
			}
			if i+1 < len(qSal.Words) {
				next := qSal.Words[i+1].Norm
				if len(next) >= 2 && !quoteStopwords[next] {
					quoteBeforeAnchor[stemToken(next)] = true
				}
			}
		}
	}
	if len(droppedQuoteNouns) == 0 {
		// No concrete noun from any cited quote was dropped (e.g. "soccer" -> "soccer player").
		return true
	}

	// Inspect every new concrete noun / proper noun introduced in the claim.
	for i, w := range claimSalient.Words {
		if !w.IsConcreteNoun {
			continue
		}
		if paraphraseGlueWords[w.Norm] || currencyOrUnitIgnore[w.Norm] || unitExpansionNouns[w.Norm] {
			continue
		}
		if tokenMatchesSet(w.Norm, qSet) || hyphenatedTokenMatchesSet(w.Norm, qSet) {
			continue
		}
		// 1. A brand-new proper noun / named entity (e.g. MySQL, Tesla) while dropping a quote noun is rejected.
		if w.IsProperNoun {
			return false
		}
		// 2. Compound qualification allowance: allow a generic head noun ONLY when immediately
		//    preceded by a preserved non-numeric quote concrete noun/stem (e.g. "soccer player"
		//    where "soccer" is preserved, or "refunding credit" where "refund" is preserved).
		//    Modifiers ("favorite car") and amounts ("$500 bonus") do NOT qualify.
		if i > 0 {
			prev := claimSalient.Words[i-1]
			if !quoteStopwords[prev.Norm] && !paraphraseGlueWords[prev.Norm] &&
				!prev.IsModifier && !tokenHasDigit(prev.Norm) &&
				tokenMatchesSet(prev.Norm, quoteConcreteSet) {
				continue
			}
		}
		// 3. Same-anchor slot replacement: claim placed new noun `w` in the exact slot relative to a
		//    shared anchor where a dropped quote noun originally appeared (e.g. "favorite car" vs
		//    "favorite phone", "$500 bonus" vs "$500 refund", "MySQL failover" vs "Postgres failover").
		if i > 0 {
			prev := claimSalient.Words[i-1].Norm
			if len(prev) >= 2 && !quoteStopwords[prev] && quoteAfterAnchor[stemToken(prev)] {
				return false
			}
		}
		if i+1 < len(claimSalient.Words) {
			next := claimSalient.Words[i+1].Norm
			if len(next) >= 2 && !quoteStopwords[next] && quoteBeforeAnchor[stemToken(next)] {
				return false
			}
		}
		// 4. Any remaining ungrounded concrete noun introduced while dropping a quote concrete noun is rejected.
		return false
	}
	return true
}

func hyphenatedTokenMatchesSet(norm string, qSet map[string]bool) bool {
	if !strings.ContainsAny(norm, ".-_%") {
		return false
	}
	parts := strings.FieldsFunc(norm, func(r rune) bool { return r == '.' || r == '-' || r == '_' || r == '%' })
	matchedAny := false
	for _, p := range parts {
		if (len(p) < 2 && !isDigitsOnlyToken(p)) || quoteStopwords[p] {
			continue
		}
		if !tokenMatchesSet(p, qSet) {
			return false
		}
		matchedAny = true
	}
	return matchedAny
}

// HasQuestionEntitySubstitution returns true when an LLM-synthesized claim injects a concrete
// noun or entity from the user's question (e.g. "car") that is absent from the cited note
// ("samsung is my favorite phone") while dropping a concrete noun from that note ("phone").
func HasQuestionEntitySubstitution(question, claimText, quoteText string) bool {
	qSal := ExtractSalientEntities(question)
	if len(qSal.ConcreteNouns) == 0 {
		return false
	}
	_, noteSet, _ := quoteTokenSets([]string{quoteText})
	if len(noteSet) == 0 {
		return false
	}
	cToks := contentTokens(claimText)
	claimSet := make(map[string]bool, len(cToks)*2)
	for _, tok := range cToks {
		claimSet[tok] = true
		claimSet[stemToken(tok)] = true
	}

	injected := false
	for _, qn := range qSal.ConcreteNouns {
		if paraphraseGlueWords[qn] || currencyOrUnitIgnore[qn] || unitExpansionNouns[qn] {
			continue
		}
		if tokenMatchesSet(qn, claimSet) && !tokenMatchesSet(qn, noteSet) {
			injected = true
			break
		}
	}
	if !injected {
		return false
	}
	// Confirm at least one concrete noun in the note was omitted from the claim.
	noteSal := ExtractSalientEntities(quoteText)
	for _, nn := range noteSal.ConcreteNouns {
		if paraphraseGlueWords[nn] || currencyOrUnitIgnore[nn] {
			continue
		}
		if !tokenMatchesSet(nn, claimSet) {
			return true
		}
	}
	return false
}
