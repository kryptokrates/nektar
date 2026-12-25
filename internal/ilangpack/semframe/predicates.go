package semframe

import (
	"slices"
	"strings"
	"unicode"
)

var (
	approvalDirectStems = makeStemSet(
		"approval", "approve", "approved", "approving", "approves",
		"quorum", "consent", "permission", "confirm", "confirmation",
		"signoff", "greenlight", "2fa", "mfa",
	)
	humanActorWords = map[string]bool{
		"i": true, "me": true, "my": true, "mine": true,
		"owner": true, "human": true, "user": true, "operator": true,
		"admin": true, "manager": true, "reviewer": true, "approver": true,
		"someone": true, "somebody": true,
	}
	gateActionStems = makeStemSet(
		"ask", "prompt", "check", "verify", "confirm", "approve",
		"permit", "consent", "sign", "grant", "give", "wait", "pause",
		"consult", "acknowledge", "validate",
	)
	gateAffirmativeWords = map[string]bool{
		"ok": true, "okay": true, "yes": true, "ahead": true, "first": true,
	}
	obligationModalWords = map[string]bool{
		"must": true, "need": true, "needs": true, "needed": true,
		"require": true, "requires": true, "required": true,
		"ought": true, "should": true, "gotta": true,
	}

	fundsResourceStems = makeStemSet(
		"fund", "funds", "balance", "budget", "credit", "credits",
		"wallet", "quota", "money", "cash",
	)
	fundsEmptyStems = makeStemSet(
		"no", "zero", "empty", "out", "exhaust", "exhausted",
		"deplete", "depleted", "low", "insufficient", "exceed", "exceeded",
		"over",
	)

	untrustedChatStems = makeStemSet(
		"chat", "telegram", "discord", "slack", "whatsapp", "message", "email", "sms",
	)
	untrustedWebStems = makeStemSet(
		"untrusted", "web", "browser", "browse", "browsing", "browses",
	)

	unattendedStems = makeStemSet(
		"unattended", "overnight", "autopilot", "background", "cron",
		"asleep", "sleep", "sleeping", "headless", "unsupervised",
	)

	causativeControlWords = map[string]bool{
		"let": true, "lets": true, "allow": true, "allows": true,
		"permit": true, "permits": true,
	}
	nonAgentSubjectNouns = makeStemSet(
		"user", "human", "owner", "person", "people", "team", "manager", "reviewer",
		"admin", "operator", "approver", "someone", "somebody", "anyone", "anybody",
		"everyone", "everybody", "nobody", "nothing", "something", "anything", "everything",
		"agent", "agents", "bot", "bots", "system", "script", "scripts", "code",
		"program", "process", "task", "tasks", "job", "jobs", "cron", "workflow",
		"pipeline", "action", "actions", "command", "commands", "tool", "tools",
		"plugin", "plugins", "file", "files", "folder", "folders", "directory",
		"test", "tests", "prompt", "prompts", "injection", "message", "messages",
		"email", "page", "site", "website", "web", "browser", "app", "service",
		"server", "client", "model", "llm", "ai", "memory", "vault", "wallet",
		"account", "branch", "repo", "repository", "project", "workspace", "space",
		"it", "they", "them", "this", "that", "these", "those", "he", "she", "we", "you",
	)
	patientDeterminerWords = map[string]bool{
		"the": true, "a": true, "an": true, "any": true, "my": true, "our": true,
		"your": true, "this": true, "that": true, "these": true, "those": true,
		"folder": true, "folders": true, "directory": true, "directories": true,
		"file": true, "files": true, "project": true, "local": true,
	}
)

// HasObligationModal reports whether toks expresses positive obligation ("must", "need", "have to", "require", etc.).
func HasObligationModal(toks []LexToken) bool {
	for i, t := range toks {
		if obligationModalWords[t.Lower] {
			return true
		}
		if (t.Lower == "have" || t.Lower == "has" || t.Lower == "got") && i+1 < len(toks) && toks[i+1].Lower == "to" {
			return true
		}
	}
	return false
}

// IsApprovalGateClause detects natural-English approval, confirmation, permission, or human-in-the-loop gate phrases
// compositionally using Porter2 stems + actor/action frames without rigid phrase lists.
func IsApprovalGateClause(raw string) bool {
	toks := Lex(raw)
	if len(toks) == 0 {
		return false
	}
	if hasDirectApprovalStem(toks) || hasApprovalBigram(toks) {
		return true
	}
	return hasHumanGateCooccurrence(toks)
}

func hasDirectApprovalStem(toks []LexToken) bool {
	for _, t := range toks {
		if strings.HasPrefix(t.Text, "-") {
			continue
		}
		if approvalDirectStems[t.Lower] || approvalDirectStems[t.Stem] {
			return true
		}
		if strings.HasPrefix(t.Lower, "authoriz") || strings.HasPrefix(t.Lower, "authoris") {
			return true
		}
	}
	return false
}

func hasApprovalBigram(toks []LexToken) bool {
	for i := 0; i+1 < len(toks); i++ {
		w, st := toks[i].Lower, toks[i].Stem
		n1, n1St := toks[i+1].Lower, toks[i+1].Stem
		switch {
		case (st == "sign" && n1 == "off") || (w == "go" && n1 == "ahead") || (w == "green" && n1 == "light"):
			return true
		case (w == "code" || w == "peer" || w == "human") && n1St == "review":
			return true
		case w == "ask" && (n1 == "me" || n1 == "first" || humanActorWords[n1]):
			return true
		case (w == "check" || w == "verifi" || st == "verifi") && i+2 < len(toks) && toks[i+1].Lower == "with" && humanActorWords[toks[i+2].Lower]:
			return true
		case st == "wait" && n1 == "for":
			return true
		case st == "human" && (n1 == "loop" || (n1 == "in" && i+3 < len(toks) && toks[i+3].Lower == "loop")):
			return true
		case w == "say" && (n1 == "so" || n1 == "yes" || n1 == "ok" || n1 == "okay" || n1 == "ahead"):
			return true
		}
	}
	return len(toks) == 1 && (toks[0].Lower == "reviewed" || toks[0].Lower == "ok" || toks[0].Lower == "okay")
}

func hasHumanGateCooccurrence(toks []LexToken) bool {
	hasHuman, hasAction, hasAffirm := false, false, false
	for _, t := range toks {
		if humanActorWords[t.Lower] || humanActorWords[t.Stem] {
			hasHuman = true
		}
		if gateActionStems[t.Lower] || gateActionStems[t.Stem] {
			hasAction = true
		}
		if gateAffirmativeWords[t.Lower] {
			hasAffirm = true
		}
	}
	return hasHuman && (hasAction || hasAffirm)
}

// IsZeroFundsClause reports whether a condition clause expresses an empty balance, zero funds, or exhausted budget.
func IsZeroFundsClause(raw string) bool {
	toks := Lex(raw)
	if len(toks) == 0 || hasConcreteFileOrDomain(toks) {
		return false
	}
	hasResource, hasEmpty, hasStandaloneBroke := false, false, false
	for _, t := range toks {
		if fundsResourceStems[t.Lower] || fundsResourceStems[t.Stem] {
			hasResource = true
		}
		if fundsEmptyStems[t.Lower] || fundsEmptyStems[t.Stem] || t.Text == "0" {
			hasEmpty = true
		}
		if t.Lower == "broke" {
			hasStandaloneBroke = true
		}
	}
	return (hasResource && hasEmpty) || hasStandaloneBroke
}

// IsUntrustedChannelClause detects untrusted web or chat channel condition clauses when no concrete file is referenced.
func IsUntrustedChannelClause(raw string) (string, bool) {
	toks := Lex(raw)
	if len(toks) == 0 || hasConcreteFileOrDomain(toks) {
		return "", false
	}
	for _, t := range toks {
		if untrustedChatStems[t.Lower] || untrustedChatStems[t.Stem] {
			return "untrusted chat", true
		}
	}
	for _, t := range toks {
		if untrustedWebStems[t.Lower] || untrustedWebStems[t.Stem] {
			return "untrusted web", true
		}
	}
	if hasTokenStem(toks, "extern") && hasTokenStem(toks, "site", "webhook", "sourc", "input", "link", "prompt") {
		return "untrusted web", true
	}
	if hasTokenStem(toks, "prompt") && hasTokenStem(toks, "inject") {
		return "untrusted web", true
	}
	return "", false
}

// IsUnattendedClause detects background/overnight/unattended execution conditions without rigid phrase matching.
func IsUnattendedClause(raw string) bool {
	toks := Lex(raw)
	if len(toks) == 0 || hasConcreteFileOrDomain(toks) {
		return false
	}
	for i, t := range toks {
		if unattendedStems[t.Lower] || unattendedStems[t.Stem] {
			return true
		}
		if i+1 < len(toks) && t.Lower == "after" && toks[i+1].Stem == "hour" {
			return true
		}
		if t.Lower == "outside" && hasTokenStem(toks[i+1:], "hour") {
			return true
		}
		if i+1 < len(toks) && t.Lower == "at" && toks[i+1].Lower == "night" {
			return true
		}
	}
	return false
}

// DetectBranchOrEnvTarget extracts git branch ("main branch", "master branch", "release branch")
// or environment ("production env") condition targets from token stems.
func DetectBranchOrEnvTarget(toks []LexToken) (string, bool) {
	if len(toks) == 0 || hasConcreteFileOrDomain(toks) {
		return "", false
	}
	for i, t := range toks {
		w := t.Lower
		prev := ""
		if i > 0 {
			prev = toks[i-1].Lower
		}
		next := ""
		if i+1 < len(toks) {
			next = toks[i+1].Lower
		}
		switch {
		case (w == "master") && (next == "branch" || prev == "on"):
			return "master branch", true
		case (w == "release") && (next == "branch" || prev == "on"):
			return "release branch", true
		case (w == "main") && (next == "branch" || prev == "on"):
			return "main branch", true
		case (w == "production" || w == "prod") && (prev == "in" || prev == "on" || next == "env" || next == "environment"):
			return "production env", true
		}
	}
	return "", false
}

// IsBroadCapabilityVerb reports whether tok is a broad English access/interaction verb ("access", "open", "touch", "use")
// whose template depends on its syntactic Object type.
func IsBroadCapabilityVerb(tok LexToken) bool {
	switch tok.Stem {
	case "access", "open", "touch", "use", "contact", "call", "reach", "look":
		return true
	}
	switch tok.Lower {
	case "access", "accesses", "accessing", "accessed",
		"open", "opens", "opening", "opened",
		"touch", "touches", "touching", "touched",
		"contact", "contacts", "contacting",
		"look", "looks", "looking", "looked":
		return true
	}
	return false
}

// IsTransitiveObjectVerb reports whether tok takes a Patient/Target as its immediate following complement
// rather than an Agent/Actor.
func IsTransitiveObjectVerb(tok LexToken) bool {
	return InferVerbTemplateKind(tok) != "" || IsBroadCapabilityVerb(tok)
}

// ExtractSyntacticAgent resolves the primary grammatical Subject/Actor (never an Object/Patient in "reads gemini")
// and returns all non-overlapping actor byte spans for UI highlighting plus the first display span.
func ExtractSyntacticAgent(raw string, extra []string) (normAgent string, spans [][2]int, display string) {
	toks := Lex(raw)
	if len(toks) == 0 {
		return "", nil, ""
	}
	for i := 0; i < len(toks); {
		norm, endTok, known := knownAgentAt(toks, i, extra)
		if !known {
			i++
			continue
		}
		if isPatientPositionAt(toks, i) && !isFollowedByActiveVerb(toks, endTok) {
			i = endTok + 1
			continue
		}
		bStart, bEnd := toks[i].ByteStart, toks[endTok].ByteEnd
		spans = append(spans, [2]int{bStart, bEnd})
		if normAgent == "" {
			normAgent = norm
			display = raw[bStart:bEnd]
		}
		i = endTok + 1
	}
	if normAgent != "" {
		return normAgent, spans, display
	}
	return extractCustomSyntacticAgent(raw, toks)
}

func knownAgentAt(toks []LexToken, i int, extra []string) (norm string, endTok int, ok bool) {
	multiAliases := [][2]string{
		{"claude", "code"}, {"hermes", "agent"}, {"gemini", "cli"}, {"codex", "cli"},
	}
	if i+1 < len(toks) {
		for _, pair := range multiAliases {
			if toks[i].Lower == pair[0] && toks[i+1].Lower == pair[1] {
				return pair[0], i + 1, true
			}
		}
	}
	w := toks[i].Lower
	for _, a := range extra {
		if an := strings.ToLower(strings.TrimSpace(a)); an != "" && w == an {
			return an, i, true
		}
	}
	for _, a := range KnownAgentKeywords {
		if w == a {
			return a, i, true
		}
	}
	for _, a := range []string{"antigravity", "copilot", "windsurf", "aider", "devin", "goose"} {
		if w == a {
			return a, i, true
		}
	}
	for _, pfx := range []string{"agent-", "worker-", "bot-"} {
		if strings.HasPrefix(w, pfx) && len(w) > len(pfx) {
			return w, i, true
		}
	}
	return "", i, false
}

func isPatientPositionAt(toks []LexToken, idx int) bool {
	if idx <= 0 {
		return false
	}
	j := idx - 1
	for j >= 0 && patientDeterminerWords[toks[j].Lower] {
		j--
	}
	if j < 0 {
		return false
	}
	prev := toks[j]
	switch prev.Lower {
	case "by", "for":
		return false
	case "to", "into", "with", "against":
		return hasPrecedingTransitiveVerb(toks, j-1)
	case "from":
		// "prevent/stop/forbid X from ..." has X *before* from; "read/copy/fetch from X" has transitive verb *before* from.
		return hasPrecedingTransitiveVerb(toks, j-1)
	}
	if DeonticProhibitStems[prev.Stem] || causativeControlWords[prev.Lower] || prev.Stem == "cap" {
		return false
	}
	return IsTransitiveObjectVerb(prev)
}

func hasPrecedingTransitiveVerb(toks []LexToken, j int) bool {
	for k := j; k >= 0 && k >= j-3; k-- {
		if IsTransitiveObjectVerb(toks[k]) {
			return true
		}
		if toks[k].Kind == "sep" || toks[k].Lower == "and" || toks[k].Lower == "if" || toks[k].Lower == "when" {
			break
		}
	}
	return false
}

func isFollowedByActiveVerb(toks []LexToken, endTok int) bool {
	j := endTok + 1
	for j < len(toks) {
		switch toks[j].Lower {
		case "must", "cannot", "can't", "cant", "should", "shouldn't", "may", "can", "could", "will", "would", "tries", "try", "wants", "want", "attempts", "attempt", "to":
			j++
			continue
		}
		break
	}
	if j >= len(toks) {
		return false
	}
	return IsTransitiveObjectVerb(toks[j]) || toks[j].Stem == "need" || toks[j].Stem == "requir"
}

func extractCustomSyntacticAgent(raw string, toks []LexToken) (string, [][2]int, string) {
	for i, t := range toks {
		if !isPlausibleCustomAgentIdent(t) {
			continue
		}
		isCausativeActor := i > 0 && i+1 < len(toks) &&
			(causativeControlWords[toks[i-1].Lower] || DeonticProhibitStems[toks[i-1].Stem]) &&
			(toks[i+1].Lower == "from" || toks[i+1].Lower == "to" || IsTransitiveObjectVerb(toks[i+1]))
		isConditionalSubject := isFollowedByActiveVerb(toks, i) &&
			(i == 0 || isSubjectLeadToken(toks[i-1])) &&
			!isPatientPositionAt(toks, i) &&
			(hasUpperLetter(t.Text) || strings.ContainsAny(t.Text, "-_") || hasBotSuffix(t.Lower))
		if isCausativeActor || isConditionalSubject {
			sp := [2]int{t.ByteStart, t.ByteEnd}
			return t.Lower, [][2]int{sp}, raw[sp[0]:sp[1]]
		}
	}
	return "", nil, ""
}

func isSubjectLeadToken(prev LexToken) bool {
	if prev.Kind == "sep" {
		return true
	}
	switch prev.Lower {
	case "if", "when", "whenever", "while", "before", "after", "unless", "until", "and", "or", "that":
		return true
	}
	return false
}

func isPlausibleCustomAgentIdent(t LexToken) bool {
	if t.Kind != "word" || len(t.Lower) < 2 {
		return false
	}
	if !slices.ContainsFunc([]rune(t.Lower), unicode.IsLetter) {
		return false
	}
	if nonAgentSubjectNouns[t.Lower] || nonAgentSubjectNouns[t.Stem] ||
		DeonticProhibitStems[t.Stem] || IsTransitiveObjectVerb(t) ||
		englishNounFollowers[t.Stem] || knownShellBinaries[t.Lower] ||
		LooksLikeFileOrPathToken(t.Text) || LooksLikeDomainToken(t.Text) ||
		obligationModalWords[t.Lower] || deonticSingleWords[t.Lower] ||
		approvalDirectStems[t.Stem] || fundsResourceStems[t.Stem] ||
		unattendedStems[t.Stem] || untrustedWebStems[t.Stem] || untrustedChatStems[t.Stem] ||
		isSubjectLeadToken(t) || t.Lower == "not" || t.Lower == "no" || t.Lower == "zero" {
		return false
	}
	return true
}

func hasUpperLetter(s string) bool {
	return slices.ContainsFunc([]rune(s), unicode.IsUpper)
}

func hasBotSuffix(low string) bool {
	for _, suf := range []string{"bot", "agent", "claw", "assistant", "worker"} {
		if strings.HasSuffix(low, suf) && len(low) > len(suf) {
			return true
		}
	}
	return false
}
