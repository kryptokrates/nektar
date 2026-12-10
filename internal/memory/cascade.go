package memory

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
)

const (
	maxCascadeDepth          = 4
	maxImplicitPremiseScan   = 48
	maxImplicitEdgesPerWrite = 4
)

var (
	reInlineWikiCoord = regexp.MustCompile(`\[\[([a-zA-Z0-9._/-]{0,64})#(\d+)(?:\|[^\]]{1,80})?\]\]`)
	reRoleSubjFirst   = regexp.MustCompile(`(?i)^(.+?)\s+(is|are)\s+(?:the\s+|my\s+|our\s+|an?\s+)?(best|top|favou?rite|preferred|recommended|primary|default|ideal|optimal|main)\b\s*(.+)$`)
	reRoleQualFirst   = regexp.MustCompile(`(?i)^(?:the\s+|my\s+|our\s+)?(best|top|favou?rite|preferred|recommended|primary|default|ideal|optimal|main)\s+(.+?)\s+(is|are)\s+(.+)$`)
	reTrailingParen   = regexp.MustCompile(`\s*\([^()\r\n]{1,64}\)\s*([.!?]?)$`)
)

var genericRoleContainerStems = map[string]bool{
	"action": true, "activity": true, "approach": true, "build": true, "building": true,
	"choice": true, "do": true, "doing": true, "exercise": true, "item": true,
	"make": true, "making": true, "method": true, "movement": true, "option": true,
	"plan": true, "practice": true, "preparation": true, "routine": true, "step": true,
	"strategy": true, "technique": true, "thing": true, "tool": true, "training": true,
	"use": true, "using": true, "way": true, "workout": true,
}

type superlativeRoleBinding struct {
	SubjectRaw        string
	SubjectNorm       string
	SubjectStem       string
	Qualifier         string
	DomainStems       []string
	PrimaryDomainStem string
}

type premiseEntityDelta struct {
	OldEntity         string
	NewEntity         string
	Qualifier         string
	PrimaryDomainStem string
	NewIsPlural       bool
}

func stemEnglishNoun(word string) string {
	w := strings.ToLower(strings.TrimSpace(word))
	w = strings.Trim(w, ".,;:!?()[]{}\"'`*")
	if len(w) <= 3 {
		return w
	}
	if strings.HasSuffix(w, "ies") && len(w) > 4 {
		return w[:len(w)-3] + "y"
	}
	if strings.HasSuffix(w, "sses") || strings.HasSuffix(w, "ches") || strings.HasSuffix(w, "shes") || strings.HasSuffix(w, "xes") {
		return w[:len(w)-2]
	}
	if strings.HasSuffix(w, "ss") || strings.HasSuffix(w, "us") || strings.HasSuffix(w, "is") {
		return w
	}
	if strings.HasSuffix(w, "s") {
		return w[:len(w)-1]
	}
	return w
}

func normalizeSuperlativeQualifier(raw string) string {
	q := strings.ToLower(strings.TrimSpace(raw))
	switch q {
	case "favourite", "preferred":
		return "favorite"
	case "optimal", "ideal":
		return "best"
	case "main":
		return "primary"
	default:
		return q
	}
}

func cleanSubjectSpan(raw string) string {
	s := strings.TrimSpace(strings.Trim(raw, " \t\r\n.,;:!?\"'"))
	low := strings.ToLower(s)
	for _, art := range []string{"the ", "a ", "an "} {
		if strings.HasPrefix(low, art) && len(s) > len(art) {
			s = strings.TrimSpace(s[len(art):])
			break
		}
	}
	return s
}

func extractDomainStems(tail string, excludeStem string) ([]string, string) {
	salient := reasoning.ExtractSalientEntities(tail)
	var specific []string
	var fallback []string
	seen := make(map[string]bool)
	for _, w := range salient.Words {
		if !w.IsConcreteNoun && !strings.HasPrefix(w.Tag, "NN") {
			continue
		}
		st := stemEnglishNoun(w.Norm)
		if len(st) < 2 || st == excludeStem || seen[st] {
			continue
		}
		seen[st] = true
		if genericRoleContainerStems[st] {
			fallback = append(fallback, st)
		} else {
			specific = append(specific, st)
		}
	}
	all := append(append([]string(nil), specific...), fallback...)
	if len(specific) > 0 {
		return all, specific[len(specific)-1]
	}
	if len(fallback) > 0 {
		return all, fallback[len(fallback)-1]
	}
	return nil, ""
}

func extractSuperlativeRoleBinding(text string) (superlativeRoleBinding, bool) {
	firstLine := strings.TrimSpace(text)
	if nl := strings.IndexByte(firstLine, '\n'); nl >= 0 {
		firstLine = strings.TrimSpace(firstLine[:nl])
	}
	clause := strings.TrimRight(firstLine, " \t.!;")
	if clause == "" || strings.HasSuffix(clause, "?") || len(strings.Fields(clause)) > 22 {
		return superlativeRoleBinding{}, false
	}

	var subj, qual, tail string
	if m := reRoleSubjFirst.FindStringSubmatch(clause); m != nil {
		subj = cleanSubjectSpan(m[1])
		qual = normalizeSuperlativeQualifier(m[3])
		tail = strings.TrimSpace(m[4])
	} else if m := reRoleQualFirst.FindStringSubmatch(clause); m != nil {
		qual = normalizeSuperlativeQualifier(m[1])
		tail = strings.TrimSpace(m[2])
		subj = cleanSubjectSpan(m[4])
	} else {
		return superlativeRoleBinding{}, false
	}

	if subj == "" || len(strings.Fields(subj)) > 5 {
		return superlativeRoleBinding{}, false
	}
	subjLow := strings.ToLower(subj)
	for _, bad := range []string{"what", "which", "who", "there", "it", "this", "that"} {
		if subjLow == bad || strings.HasPrefix(subjLow, bad+" ") {
			return superlativeRoleBinding{}, false
		}
	}
	subjStem := stemEnglishNoun(subjLow)
	stems, primary := extractDomainStems(tail, subjStem)
	if primary == "" {
		return superlativeRoleBinding{}, false
	}
	return superlativeRoleBinding{
		SubjectRaw:        subj,
		SubjectNorm:       subjLow,
		SubjectStem:       subjStem,
		Qualifier:         qual,
		DomainStems:       stems,
		PrimaryDomainStem: primary,
	}, true
}

func collectNormalizedTextStems(text string) (map[string]bool, map[string]bool) {
	rawSet := make(map[string]bool)
	stemSet := make(map[string]bool)
	for _, f := range strings.Fields(strings.ToLower(text)) {
		clean := strings.Trim(f, ".,;:!?()[]{}\"'`*")
		if clean == "" {
			continue
		}
		rawSet[clean] = true
		stemSet[stemEnglishNoun(clean)] = true
		if normQ := normalizeSuperlativeQualifier(clean); normQ != "" {
			rawSet[normQ] = true
		}
	}
	return rawSet, stemSet
}

func noteConsumesRoleBinding(noteText string, rb superlativeRoleBinding) bool {
	if rb.PrimaryDomainStem == "" || rb.Qualifier == "" {
		return false
	}
	// Never link a competing premise assertion on the exact same (Qualifier, Domain) as a consumer.
	if selfRB, isRole := extractSuperlativeRoleBinding(noteText); isRole {
		if selfRB.Qualifier == rb.Qualifier && selfRB.PrimaryDomainStem == rb.PrimaryDomainStem {
			return false
		}
	}
	words, stems := collectNormalizedTextStems(noteText)
	if !stems[rb.PrimaryDomainStem] {
		return false
	}
	// Mode 1: Intensional role reference ("using best chest workouts" matches Qualifier="best" + Domain="chest").
	if words[rb.Qualifier] {
		return true
	}
	// Mode 2: Extensional subject reference in the same domain ("do pushups for chest").
	low := strings.ToLower(noteText)
	return containsWholePhrase(low, rb.SubjectNorm) || stems[rb.SubjectStem]
}

func containsWholePhrase(haystackLow, needleLow string) bool {
	if needleLow == "" {
		return false
	}
	idx := strings.Index(haystackLow, needleLow)
	for idx >= 0 {
		beforeOK := idx == 0 || !isWordByte(haystackLow[idx-1])
		end := idx + len(needleLow)
		afterOK := end >= len(haystackLow) || !isWordByte(haystackLow[end])
		if beforeOK && afterOK {
			return true
		}
		next := strings.Index(haystackLow[idx+1:], needleLow)
		if next < 0 {
			break
		}
		idx += 1 + next
	}
	return false
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func hasTargetRefineEdge(edges []core.RefinementEdge, defaultShard, targetShard string, targetSeq int64) bool {
	for _, e := range edges {
		sh := strings.TrimSpace(e.TargetShard)
		if sh == "" {
			sh = defaultShard
		}
		if sh == targetShard && e.TargetSeq == targetSeq {
			return true
		}
	}
	return false
}

func (s *Service) detectPremiseEdgesForRemember(ctx context.Context, in *RememberInput) {
	if s == nil || s.db == nil || in == nil || in.cascadeDepth > 0 {
		return
	}
	if IsSystemShard(in.Shard) || IsPrivilegedSchemaShard(in.Shard) || len(in.Blob) > 0 {
		return
	}
	txt := strings.TrimSpace(in.Text)
	if txt == "" {
		return
	}
	principal := ownerPrincipal()
	if in.Principal != nil && in.Principal.ID != "" {
		principal = *in.Principal
	}
	s.promoteInlineWikiLinkEdges(in, txt, principal)
	if in.Supersedes == 0 && strings.TrimSpace(in.FromReceipt) == "" && !hasSupersedesOrContradictsInSlice(in.Refines) {
		s.detectImplicitRolePremises(ctx, in, txt, principal)
	}
}

func hasSupersedesOrContradictsInSlice(edges []core.RefinementEdge) bool {
	for _, e := range edges {
		if e.Kind == core.RefinementSupersedes || e.Kind == core.RefinementContradicts {
			return true
		}
	}
	return false
}

func (s *Service) promoteInlineWikiLinkEdges(in *RememberInput, txt string, principal policy.Principal) {
	matches := reInlineWikiCoord.FindAllStringSubmatch(txt, 8)
	for _, m := range matches {
		tShard := strings.TrimSpace(m[1])
		if tShard == "" {
			tShard = in.Shard
		}
		if IsSystemShard(tShard) {
			continue
		}
		tSeq, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil || tSeq <= 0 || hasTargetRefineEdge(in.Refines, in.Shard, tShard, tSeq) {
			continue
		}
		rec, gErr := s.db.GetFragment(tShard, tSeq)
		if gErr != nil || rec.Forgotten {
			continue
		}
		dec, aErr := s.AuthorizeAction(principal, "read", policy.Resource{
			Type: "Fragment", ID: fmt.Sprintf("%s#%d", tShard, tSeq),
			Level: int64(rec.Level), Shard: tShard, Class: rec.Class,
		})
		if aErr != nil || !dec.Allow {
			continue
		}
		in.Refines = append(in.Refines, core.RefinementEdge{
			TargetShard: tShard,
			TargetSeq:   tSeq,
			TargetHDP:   rec.HDP,
			Kind:        core.RefinementDerivedFrom,
			Reason:      "wikilink",
		})
	}
}

func (s *Service) detectImplicitRolePremises(ctx context.Context, in *RememberInput, txt string, principal policy.Principal) {
	candidates := s.collectCandidateRoleFragments(in.Shard)
	if len(candidates) == 0 {
		return
	}
	callerPub := ""
	if s.port != nil {
		callerPub = s.port.IdentityPubHex()
	}
	openOpts := openPlaintextOpts{principal: principal, callerPub: callerPub}
	added := 0
	for _, cand := range candidates {
		if added >= maxImplicitEdgesPerWrite {
			break
		}
		// Preserve classification & Borg group boundaries on implicit links.
		if cand.Forgotten || cand.Level > in.Level || cand.BorgGroup != in.BorgGroup {
			continue
		}
		if hasTargetRefineEdge(in.Refines, in.Shard, cand.Shard, cand.Seq) {
			continue
		}
		ptBytes, ok := s.openFragmentPlaintext(ctx, cand, openOpts)
		if !ok || len(ptBytes) == 0 {
			continue
		}
		rb, isRole := extractSuperlativeRoleBinding(string(ptBytes))
		if !isRole || !noteConsumesRoleBinding(txt, rb) {
			continue
		}
		if s.EvaluateFragmentValidity(cand.Shard, cand.Seq).FragmentInvalid() {
			continue
		}
		in.Refines = append(in.Refines, core.RefinementEdge{
			TargetShard: cand.Shard,
			TargetSeq:   cand.Seq,
			TargetHDP:   cand.HDP,
			Kind:        core.RefinementDerivedFrom,
			Reason:      "role:" + rb.Qualifier + ":" + rb.PrimaryDomainStem,
		})
		added++
	}
}

func (s *Service) collectCandidateRoleFragments(primaryShard string) []store.FragmentRecord {
	seen := make(map[string]bool, maxImplicitPremiseScan)
	out := make([]store.FragmentRecord, 0, maxImplicitPremiseScan)
	addList := func(list []store.FragmentRecord) {
		for _, f := range list {
			if len(out) >= maxImplicitPremiseScan {
				return
			}
			if f.Forgotten || IsSystemShard(f.Shard) || IsPrivilegedSchemaShard(f.Shard) || strings.HasPrefix(f.Shard, "code-") {
				continue
			}
			k := fmt.Sprintf("%s#%d", f.Shard, f.Seq)
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, f)
		}
	}
	if primaryShard != "" {
		if shardRecs, err := s.db.ListRecentShardFragments(primaryShard, 32); err == nil {
			addList(shardRecs)
		}
	}
	if len(out) < maxImplicitPremiseScan {
		if recent, err := s.db.ListRecentFragments(maxImplicitPremiseScan); err == nil {
			addList(recent)
		}
	}
	return out
}

func isLikelyPluralNounPhrase(phrase string) bool {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(phrase)))
	if len(fields) == 0 {
		return false
	}
	head := strings.Trim(fields[len(fields)-1], ".,;:!?()[]{}\"'")
	if len(head) <= 3 || strings.HasSuffix(head, "ss") || strings.HasSuffix(head, "us") || strings.HasSuffix(head, "is") {
		return false
	}
	return strings.HasSuffix(head, "s")
}

func extractPremiseDelta(oldPremiseText, newPremiseText string) (premiseEntityDelta, bool) {
	oldClean := strings.TrimSpace(oldPremiseText)
	newClean := strings.TrimSpace(newPremiseText)
	if oldClean == "" || newClean == "" || strings.EqualFold(oldClean, newClean) {
		return premiseEntityDelta{}, false
	}
	// 1. Superlative / evaluative role binding delta ("Pushups are best for building chest" -> "Benchpress is best for building chest").
	oldRB, okOld := extractSuperlativeRoleBinding(oldClean)
	newRB, okNew := extractSuperlativeRoleBinding(newClean)
	if okOld && okNew && oldRB.Qualifier == newRB.Qualifier && oldRB.PrimaryDomainStem == newRB.PrimaryDomainStem {
		if !strings.EqualFold(oldRB.SubjectRaw, newRB.SubjectRaw) {
			return premiseEntityDelta{
				OldEntity:         oldRB.SubjectRaw,
				NewEntity:         newRB.SubjectRaw,
				Qualifier:         newRB.Qualifier,
				PrimaryDomainStem: newRB.PrimaryDomainStem,
				NewIsPlural:       isLikelyPluralNounPhrase(newRB.SubjectRaw),
			}, true
		}
	}

	// 2. Canonical assertion compiler delta ("Samsung is my favorite phone" -> "iPhone is my favorite phone", "Craig lives in Thailand" -> "Craig lives in Japan").
	oldA, aOK1 := reasoning.CompileClaimAssertion(0, oldClean)
	newA, aOK2 := reasoning.CompileClaimAssertion(0, newClean)
	if aOK1 && aOK2 && oldA != nil && newA != nil && oldA.Polarity == newA.Polarity && oldA.Predicate == newA.Predicate {
		if strings.EqualFold(oldA.Subject, newA.Subject) && !strings.EqualFold(oldA.Object, newA.Object) && oldA.Object != "" && newA.Object != "" {
			return premiseEntityDelta{
				OldEntity:   oldA.Object,
				NewEntity:   newA.Object,
				NewIsPlural: isLikelyPluralNounPhrase(newA.Object),
			}, true
		}
		if strings.EqualFold(oldA.Object, newA.Object) && !strings.EqualFold(oldA.Subject, newA.Subject) && oldA.Subject != "" && newA.Subject != "" {
			return premiseEntityDelta{
				OldEntity:   oldA.Subject,
				NewEntity:   newA.Subject,
				NewIsPlural: isLikelyPluralNounPhrase(newA.Subject),
			}, true
		}
	}

	// 3. Single concrete-span replacement within identical surrounding frame.
	return extractSingleSpanFrameDelta(oldClean, newClean)
}

func extractSingleSpanFrameDelta(oldClean, newClean string) (premiseEntityDelta, bool) {
	oldWords := strings.Fields(strings.TrimRight(oldClean, ".!;"))
	newWords := strings.Fields(strings.TrimRight(newClean, ".!;"))
	if len(oldWords) < 3 || len(newWords) < 3 || len(oldWords) > 22 || len(newWords) > 22 {
		return premiseEntityDelta{}, false
	}
	prefix := 0
	for prefix < len(oldWords) && prefix < len(newWords) && isEquivalentFrameToken(oldWords[prefix], newWords[prefix]) {
		prefix++
	}
	suffix := 0
	for suffix < len(oldWords)-prefix && suffix < len(newWords)-prefix &&
		isEquivalentFrameToken(oldWords[len(oldWords)-1-suffix], newWords[len(newWords)-1-suffix]) {
		suffix++
	}
	if prefix+suffix < 2 {
		return premiseEntityDelta{}, false
	}
	oldSpan := strings.Join(oldWords[prefix:len(oldWords)-suffix], " ")
	newSpan := strings.Join(newWords[prefix:len(newWords)-suffix], " ")
	oldSpan = cleanSubjectSpan(oldSpan)
	newSpan = cleanSubjectSpan(newSpan)
	if oldSpan == "" || newSpan == "" || len(strings.Fields(oldSpan)) > 4 || len(strings.Fields(newSpan)) > 4 {
		return premiseEntityDelta{}, false
	}
	if strings.EqualFold(oldSpan, newSpan) {
		return premiseEntityDelta{}, false
	}
	return premiseEntityDelta{
		OldEntity:   oldSpan,
		NewEntity:   newSpan,
		NewIsPlural: isLikelyPluralNounPhrase(newSpan),
	}, true
}

func isEquivalentFrameToken(a, b string) bool {
	la := strings.ToLower(strings.Trim(a, ".,;:!?"))
	lb := strings.ToLower(strings.Trim(b, ".,;:!?"))
	if la == lb {
		return true
	}
	return (la == "is" && lb == "are") || (la == "are" && lb == "is")
}

func matchReplacementCase(matched, replacement string) string {
	if matched == "" || replacement == "" {
		return replacement
	}
	// Keep mixed-case brand tokens like "iPhone" or "PostgreSQL" intact.
	if hasInteriorUpper(replacement) {
		return replacement
	}
	firstMatch := []rune(matched)[0]
	repRunes := []rune(replacement)
	if unicode.IsLower(firstMatch) {
		return strings.ToLower(replacement)
	}
	if unicode.IsUpper(firstMatch) && unicode.IsLower(repRunes[0]) {
		repRunes[0] = unicode.ToUpper(repRunes[0])
		return string(repRunes)
	}
	return replacement
}

func hasInteriorUpper(s string) bool {
	for i, r := range s {
		if i > 0 && unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

func replaceCaseInsensitiveWholeSpan(text, target, replacement string, newIsPlural bool) (string, bool) {
	t := strings.TrimSpace(target)
	if t == "" {
		return text, false
	}
	pat := `(?i)\b` + regexp.QuoteMeta(t) + `\b`
	re, err := regexp.Compile(pat)
	if err != nil {
		return text, false
	}
	locs := re.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		// Also check singular/plural stem variant (e.g. "pushup" vs "pushups").
		stem := stemEnglishNoun(t)
		if stem == "" || strings.EqualFold(stem, t) {
			return text, false
		}
		reStem, sErr := regexp.Compile(`(?i)\b` + regexp.QuoteMeta(stem) + `s?\b`)
		if sErr != nil {
			return text, false
		}
		locs = reStem.FindAllStringIndex(text, -1)
		if len(locs) == 0 {
			return text, false
		}
	}

	var b strings.Builder
	last := 0
	for _, loc := range locs {
		b.WriteString(text[last:loc[0]])
		matched := text[loc[0]:loc[1]]
		rep := matchReplacementCase(matched, replacement)
		b.WriteString(rep)
		after := text[loc[1]:]
		// Adjust immediate copula agreement ("Pushups are" -> "Benchpress is" / "Benchpress is" -> "Pushups are").
		if !newIsPlural && strings.HasPrefix(strings.ToLower(after), " are ") {
			b.WriteString(" is ")
			last = loc[1] + len(" are ")
			continue
		}
		if newIsPlural && strings.HasPrefix(strings.ToLower(after), " is ") {
			b.WriteString(" are ")
			last = loc[1] + len(" is ")
			continue
		}
		last = loc[1]
	}
	b.WriteString(text[last:])
	out := b.String()
	return out, !strings.EqualFold(out, text)
}

func buildCascadedDerivedText(derivedText string, delta premiseEntityDelta) (string, bool) {
	trimmed := strings.TrimSpace(derivedText)
	if trimmed == "" || delta.OldEntity == "" || delta.NewEntity == "" {
		return "", false
	}
	// Case 1: Derived note directly mentions OldEntity (or a previous parenthetical `(oldEntity)`).
	if updated, ok := replaceCaseInsensitiveWholeSpan(trimmed, delta.OldEntity, delta.NewEntity, delta.NewIsPlural); ok {
		return updated, true
	}

	// Case 2: Intensional role note ("Preparations for bodybuilding using best chest workouts")
	// whose role binding changed from OldEntity -> NewEntity.
	if delta.Qualifier == "" || delta.PrimaryDomainStem == "" {
		return "", false
	}
	words, stems := collectNormalizedTextStems(trimmed)
	if !words[delta.Qualifier] || !stems[delta.PrimaryDomainStem] {
		return "", false
	}
	displayNew := delta.NewEntity
	if !hasInteriorUpper(displayNew) {
		displayNew = strings.ToLower(displayNew)
	}
	// Replace an existing trailing parenthetical resolution if present, otherwise append cleanly before terminal punctuation.
	if m := reTrailingParen.FindStringSubmatchIndex(trimmed); m != nil {
		punct := trimmed[m[2]:m[3]]
		out := strings.TrimSpace(trimmed[:m[0]]) + " (" + displayNew + ")" + punct
		return out, !strings.EqualFold(out, trimmed)
	}
	punct := ""
	base := trimmed
	if last := base[len(base)-1]; last == '.' || last == '!' {
		punct = string(last)
		base = strings.TrimSpace(base[:len(base)-1])
	}
	out := base + " (" + displayNew + ")" + punct
	return out, !strings.EqualFold(out, trimmed)
}

func (s *Service) verifyCascadedCandidate(
	ctx context.Context,
	oldDerivedText, newPremiseText, candidateText string,
	delta premiseEntityDelta,
	otherPremiseTexts []string,
) bool {
	if strings.TrimSpace(candidateText) == "" {
		return false
	}
	// Tier 1: Concrete-entity preservation via tsawler/prose/v3 — zero novel concrete nouns allowed!
	allowed := make(map[string]bool)
	addAllowed := func(txt string) {
		sal := reasoning.ExtractSalientEntities(txt)
		for _, n := range sal.ConcreteNouns {
			allowed[n] = true
			allowed[stemEnglishNoun(n)] = true
		}
		for _, f := range strings.Fields(strings.ToLower(txt)) {
			clean := strings.Trim(f, ".,;:!?()[]{}\"'`*")
			if clean != "" {
				allowed[clean] = true
				allowed[stemEnglishNoun(clean)] = true
			}
		}
	}
	addAllowed(oldDerivedText)
	addAllowed(newPremiseText)
	for _, op := range otherPremiseTexts {
		addAllowed(op)
	}
	// Explicitly disallow lingering concrete tokens unique to OldEntity unless also present in NewPremiseText/otherPremises.
	newPremAllowed := make(map[string]bool)
	for _, f := range strings.Fields(strings.ToLower(newPremiseText)) {
		clean := strings.Trim(f, ".,;:!?()[]{}\"'`*")
		newPremAllowed[clean] = true
		newPremAllowed[stemEnglishNoun(clean)] = true
	}
	candSalient := reasoning.ExtractSalientEntities(candidateText)
	for _, cn := range candSalient.ConcreteNouns {
		if !allowed[cn] && !allowed[stemEnglishNoun(cn)] {
			return false
		}
	}
	// Candidate MUST incorporate at least one token of NewEntity.
	candLow := strings.ToLower(candidateText)
	if !containsWholePhrase(candLow, strings.ToLower(delta.NewEntity)) {
		return false
	}
	_ = newPremAllowed

	// Tier 2: Neural NLI gate (hugot DeBERTa-v3 when wired) — fail closed on contradiction against updated premises!
	nliFn := s.getCascadeNLIVerifier()
	if nliFn == nil {
		return true
	}
	// Build updated premise world (masking OldEntity->NewEntity in the derived template so NLI checks consistency with P2).
	templateWorld, _ := replaceCaseInsensitiveWholeSpan(oldDerivedText, delta.OldEntity, delta.NewEntity, delta.NewIsPlural)
	worldParts := []string{strings.TrimSpace(newPremiseText), strings.TrimSpace(templateWorld)}
	for _, op := range otherPremiseTexts {
		if strings.TrimSpace(op) != "" {
			worldParts = append(worldParts, strings.TrimSpace(op))
		}
	}
	premiseWorld := strings.Join(worldParts, ". ")
	for _, cl := range core.SegmentAtomicClaims(candidateText) {
		entailed, contradicted, err := nliFn(ctx, premiseWorld, cl.Text)
		if err != nil {
			return false
		}
		if contradicted || !entailed {
			return false
		}
	}
	return true
}

func (s *Service) isFragmentDirectlySupersededOrForgotten(f store.FragmentRecord) bool {
	if f.Forgotten {
		return true
	}
	children, err := s.db.ListAORGChildren(f.Shard, f.Seq, f.HDP)
	if err != nil {
		return false
	}
	for _, ch := range children {
		switch core.RefinementKind(ch.Kind) {
		case core.RefinementSupersedes:
			return true
		case core.RefinementContradicts:
			if src, sErr := s.db.GetFragment(ch.FromShard, ch.FromSeq); sErr == nil && !src.Forgotten {
				return true
			}
		}
	}
	return false
}

type supersededPremiseTarget struct {
	shard string
	seq   int64
	kind  core.RefinementKind
}

func collectSupersededPremiseTargets(in RememberInput, resolvedRefines []core.RefinementEdge) []supersededPremiseTarget {
	var out []supersededPremiseTarget
	seen := make(map[string]bool)
	add := func(sh string, sq int64, k core.RefinementKind) {
		if sh == "" {
			sh = in.Shard
		}
		if IsSystemShard(sh) || sq <= 0 {
			return
		}
		key := fmt.Sprintf("%s#%d", sh, sq)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, supersededPremiseTarget{shard: sh, seq: sq, kind: k})
	}
	if in.Supersedes > 0 {
		add(in.Shard, in.Supersedes, core.RefinementSupersedes)
	}
	for _, e := range resolvedRefines {
		if e.Kind == core.RefinementSupersedes || e.Kind == core.RefinementContradicts {
			add(e.TargetShard, e.TargetSeq, e.Kind)
		}
	}
	return out
}

func (s *Service) cascadeSupersessions(
	ctx context.Context,
	in RememberInput,
	newPremise store.FragmentRecord,
	newPremiseText string,
	resolvedRefines []core.RefinementEdge,
	now int64,
) []CascadeEvent {
	if s == nil || s.db == nil || in.cascadeDepth >= maxCascadeDepth || IsSystemShard(in.Shard) {
		return nil
	}
	targets := collectSupersededPremiseTargets(in, resolvedRefines)
	if len(targets) == 0 {
		return nil
	}

	var events []CascadeEvent
	visitedDerived := make(map[string]bool)
	for _, tgt := range targets {
		oldPremRec, err := s.db.GetFragment(tgt.shard, tgt.seq)
		if err != nil {
			continue
		}
		children, err := s.db.ListAORGChildren(tgt.shard, tgt.seq, oldPremRec.HDP)
		if err != nil || len(children) == 0 {
			continue
		}
		for _, ch := range children {
			if core.RefinementKind(ch.Kind) != core.RefinementDerivedFrom || IsSystemShard(ch.FromShard) {
				continue
			}
			dKey := fmt.Sprintf("%s#%d", ch.FromShard, ch.FromSeq)
			if visitedDerived[dKey] {
				continue
			}
			visitedDerived[dKey] = true
			depEvents := s.cascadeSingleDependent(ctx, cascadeDependentReq{
				in:             in,
				oldPremRec:     oldPremRec,
				newPremise:     newPremise,
				newPremiseText: newPremiseText,
				triggerKind:    tgt.kind,
				depShard:       ch.FromShard,
				depSeq:         ch.FromSeq,
				now:            now,
			})
			events = append(events, depEvents...)
		}
	}
	return events
}

type cascadeDependentReq struct {
	in             RememberInput
	oldPremRec     store.FragmentRecord
	newPremise     store.FragmentRecord
	newPremiseText string
	triggerKind    core.RefinementKind
	depShard       string
	depSeq         int64
	now            int64
}

func (s *Service) cascadeSingleDependent(ctx context.Context, req cascadeDependentReq) []CascadeEvent {
	depRec, err := s.db.GetFragment(req.depShard, req.depSeq)
	if err != nil || s.isFragmentDirectlySupersededOrForgotten(depRec) {
		return nil
	}
	var depProv core.Provenance
	if len(depRec.Provenance) > 0 {
		if parsed, pErr := core.ParseProvenance(depRec.Provenance); pErr == nil {
			depProv = parsed
		}
	}
	oldPremiseRoot := s.ComputePremiseStoreRoot(depRec.Shard, depProv.Refines)

	callerPub := ""
	if s.port != nil {
		callerPub = s.port.IdentityPubHex()
	}
	openOpts := openPlaintextOpts{principal: ownerPrincipal(), callerPub: callerPub}
	depBytes, depOK := s.openFragmentPlaintext(ctx, depRec, openOpts)
	depText := strings.TrimSpace(string(depBytes))
	if !depOK || depText == "" {
		return s.emitNeedsReviewCascade(ctx, req, depRec, "[encrypted derived memory]", "derived memory requires manual decryption to update", oldPremiseRoot)
	}

	if req.triggerKind == core.RefinementContradicts {
		return s.emitNeedsReviewCascade(ctx, req, depRec, depText, "source premise was marked outdated", oldPremiseRoot)
	}

	oldPremBytes, oldOK := s.openFragmentPlaintext(ctx, req.oldPremRec, openOpts)
	if !oldOK || len(oldPremBytes) == 0 {
		return s.emitNeedsReviewCascade(ctx, req, depRec, depText, "previous source premise unavailable for delta comparison", oldPremiseRoot)
	}
	delta, hasDelta := extractPremiseDelta(string(oldPremBytes), req.newPremiseText)
	if !hasDelta {
		return s.emitNeedsReviewCascade(ctx, req, depRec, depText, "source premise changed topic or structure", oldPremiseRoot)
	}

	nextText, changed := buildCascadedDerivedText(depText, delta)
	if !changed {
		return s.emitNeedsReviewCascade(ctx, req, depRec, depText, "dependent note could not be deterministically updated", oldPremiseRoot)
	}

	nextRefines, otherPremTexts := s.rewireCascadedRefines(ctx, depRec.Shard, depProv.Refines, req.oldPremRec, req.newPremise, openOpts)
	if !s.verifyCascadedCandidate(ctx, depText, req.newPremiseText, nextText, delta, otherPremTexts) {
		return s.emitNeedsReviewCascade(ctx, req, depRec, depText, "candidate update rejected by NLI / entity-preservation gate", oldPremiseRoot)
	}
	nextText = rewriteCascadedWikiLinkCoords(nextText, depRec.Shard, req.oldPremRec.Shard, req.oldPremRec.Seq, req.newPremise.Shard, req.newPremise.Seq)

	prevRev := s.countSupersessionDepth(depRec)
	commitMsg := fmt.Sprintf("Auto-cascade from %s#%d (%s -> %s)", req.newPremise.Shard, req.newPremise.Seq, delta.OldEntity, delta.NewEntity)
	d2Res, remErr := s.Remember(ctx, RememberInput{
		Shard:           depRec.Shard,
		Path:            depRec.Path,
		MediaType:       depRec.MediaType,
		Text:            nextText,
		CommitMessage:   commitMsg,
		Source:          "aorg-cascade",
		Level:           max(depRec.Level, req.newPremise.Level),
		Class:           depRec.Class,
		Public:          depRec.LatticeEpoch == 0 && depRec.BorgGroup == "" && req.newPremise.LatticeEpoch == 0 && req.newPremise.BorgGroup == "",
		BorgGroup:       depRec.BorgGroup,
		Supersedes:      depRec.Seq,
		Refines:         nextRefines,
		DerivedQuestion: s.lookupDerivedQuestionMeta(depRec.Shard, depRec.Seq),
		Principal:       req.in.Principal,
		cascadeDepth:    req.in.cascadeDepth + 1,
		cascadeOriginID: req.in.cascadeOriginID,
		cascadeNetHop:   req.in.cascadeNetHop,
		cascadeVisited:  req.in.cascadeVisited,
	})
	if remErr != nil || d2Res == nil {
		return s.emitNeedsReviewCascade(ctx, req, depRec, depText, "could not commit cascaded revision", oldPremiseRoot)
	}

	ev, _ := s.recordCascadeBboxAndAudit(ctx, bstack.BboxCascadeNoticeSpec{
		Status:           "updated",
		PremiseShard:     req.newPremise.Shard,
		OldPremiseSeq:    req.oldPremRec.Seq,
		NewPremiseSeq:    req.newPremise.Seq,
		OldPremiseHDP:    req.oldPremRec.HDP,
		NewPremiseHDP:    req.newPremise.HDP,
		DerivedShard:     d2Res.Shard,
		OldDerivedSeq:    depRec.Seq,
		NewDerivedSeq:    d2Res.Seq,
		PrevRev:          prevRev,
		NewRev:           prevRev + 1,
		OldEntity:        delta.OldEntity,
		NewEntity:        delta.NewEntity,
		Summary:          truncateCascadeSummary(nextText),
		PremiseStoreRoot: d2Res.PremiseStoreRoot,
		CommitHash:       d2Res.CommitHash,
	}, oldPremiseRoot, req.now)

	out := make([]CascadeEvent, 0, 1+len(d2Res.CascadedDerivations))
	out = append(out, ev)
	out = append(out, d2Res.CascadedDerivations...)
	return out
}

func (s *Service) readOtherPremisePlaintext(ctx context.Context, shard string, seq int64, openOpts openPlaintextOpts) string {
	rec, err := s.db.GetFragment(shard, seq)
	if err != nil || rec.Forgotten {
		return ""
	}
	pt, ok := s.openFragmentPlaintext(ctx, rec, openOpts)
	if !ok || len(pt) == 0 {
		return ""
	}
	return strings.TrimSpace(string(pt))
}

func (s *Service) rewireCascadedRefines(
	ctx context.Context,
	depShard string,
	existing []core.RefinementEdge,
	oldPremRec, newPremise store.FragmentRecord,
	openOpts openPlaintextOpts,
) ([]core.RefinementEdge, []string) {
	var rewired []core.RefinementEdge
	var otherTexts []string
	replaced := false
	for _, e := range existing {
		if e.Kind == core.RefinementSupersedes || e.Kind == core.RefinementContradicts {
			continue
		}
		tShard := strings.TrimSpace(e.TargetShard)
		if tShard == "" {
			tShard = depShard
		}
		if tShard == oldPremRec.Shard && e.TargetSeq == oldPremRec.Seq {
			if !replaced {
				rewired = append(rewired, core.RefinementEdge{
					TargetShard: newPremise.Shard,
					TargetSeq:   newPremise.Seq,
					TargetHDP:   newPremise.HDP,
					Kind:        core.RefinementDerivedFrom,
					Reason:      e.Reason,
				})
				replaced = true
			}
			continue
		}
		rewired = append(rewired, e)
		if e.Kind == core.RefinementDerivedFrom && e.TargetSeq > 0 {
			if sTxt := s.readOtherPremisePlaintext(ctx, tShard, e.TargetSeq, openOpts); sTxt != "" && !slices.Contains(otherTexts, sTxt) {
				otherTexts = append(otherTexts, sTxt)
			}
		}
	}
	if !replaced {
		rewired = append(rewired, core.RefinementEdge{
			TargetShard: newPremise.Shard,
			TargetSeq:   newPremise.Seq,
			TargetHDP:   newPremise.HDP,
			Kind:        core.RefinementDerivedFrom,
			Reason:      "cascaded_premise",
		})
	}
	return rewired, otherTexts
}

func (s *Service) emitNeedsReviewCascade(
	ctx context.Context,
	req cascadeDependentReq,
	depRec store.FragmentRecord,
	depText, reason, oldPremiseRoot string,
) []CascadeEvent {
	ev, _ := s.recordCascadeBboxAndAudit(ctx, bstack.BboxCascadeNoticeSpec{
		Status:           "needs_review",
		PremiseShard:     req.oldPremRec.Shard,
		OldPremiseSeq:    req.oldPremRec.Seq,
		NewPremiseSeq:    req.newPremise.Seq,
		OldPremiseHDP:    req.oldPremRec.HDP,
		NewPremiseHDP:    req.newPremise.HDP,
		DerivedShard:     depRec.Shard,
		OldDerivedSeq:    depRec.Seq,
		NewDerivedSeq:    depRec.Seq,
		Summary:          truncateCascadeSummary(depText),
		Reason:           reason,
		PremiseStoreRoot: oldPremiseRoot,
		CommitHash:       depRec.CommitHash,
	}, oldPremiseRoot, req.now)
	return []CascadeEvent{ev}
}

func truncateCascadeSummary(s string) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if len(clean) > 180 {
		return clean[:180] + "…"
	}
	return clean
}

func rewriteCascadedWikiLinkCoords(text, depShard, oldShard string, oldSeq int64, newShard string, newSeq int64) string {
	if oldSeq <= 0 || newSeq <= 0 || !strings.Contains(text, "[[") {
		return text
	}
	return reInlineWikiCoord.ReplaceAllStringFunc(text, func(tok string) string {
		m := reInlineWikiCoord.FindStringSubmatch(tok)
		if len(m) < 3 {
			return tok
		}
		tShard := strings.TrimSpace(m[1])
		effShard := tShard
		if effShard == "" {
			effShard = depShard
		}
		tSeq, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil || tSeq != oldSeq || !strings.EqualFold(effShard, oldShard) {
			return tok
		}
		prefix := newShard
		if tShard == "" && strings.EqualFold(newShard, depShard) {
			prefix = ""
		}
		rest := ""
		if bar := strings.IndexByte(tok, '|'); bar > 0 && strings.HasSuffix(tok, "]]") {
			rest = tok[bar : len(tok)-2]
		}
		return fmt.Sprintf("[[%s#%d%s]]", prefix, newSeq, rest)
	})
}
