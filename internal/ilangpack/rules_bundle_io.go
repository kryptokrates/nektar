package ilangpack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kryptokrates/nektar/internal/shellcanon"
)

func importedClausesToUnifiedItems(space string, clauses []string, facts []string, covered map[string]bool) []UnifiedRuleItem {
	seen := make(map[string]bool)
	out := parseImportedTxLimitFacts(space, facts, seen)

	for idx, raw := range clauses {
		norm := normalizeClauseKey(raw)
		if norm == "" || covered[norm] || seen[norm] {
			continue
		}
		seen[norm] = true
		if item, ok := parseImportedClauseItem(space, idx, raw); ok {
			out = append(out, item)
		}
	}
	return out
}

func parseImportedTxLimitFacts(space string, facts []string, seen map[string]bool) []UnifiedRuleItem {
	var out []UnifiedRuleItem
	for _, f := range facts {
		if !strings.HasPrefix(strings.TrimSpace(f), "tx_limit(") {
			continue
		}
		q := extractQuotedLiteralsLex(f)
		if len(q) != 1 {
			continue
		}
		cur := strings.ToUpper(q[0])
		amt := extractLastDigitsInAtomLex(f)
		key := "limit:" + cur + ":" + amt
		if amt == "" || seen[key] {
			continue
		}
		seen[key] = true
		what := fmt.Sprintf("Spend cap %s %s", amt, cur)
		out = append(out, UnifiedRuleItem{
			ID: "imp_" + key, Source: "imported",
			Title: what, Sentence: fmt.Sprintf("Agents cannot spend above %s %s in %s.", amt, cur, space),
			Who: "All agents", What: what, Where: space, Scope: "space", HopCount: 1, Enabled: true,
			Lanes: []ExplorerLane{{Verb: "Spend", Target: "> " + amt + " " + cur, State: "blocked"}},
		})
	}
	return out
}

func parseImportedClauseItem(space string, idx int, raw string) (UnifiedRuleItem, bool) {
	head := strings.TrimSpace(strings.SplitN(raw, ":-", 2)[0])
	target := extractMangleStringCallArgLex(raw, ":string:contains(")
	tool := extractMangleToolClassLex(raw)
	if strings.HasPrefix(head, "forbid") && (target != "" || tool != "") {
		verb := verbForTool(tool)
		tgt := nonEmptyOr(target, nonEmptyOr(tool, "restricted action"))
		var hops []ExplorerHop
		if strings.Contains(raw, "untrusted_channel(") {
			hops = append(hops, ExplorerHop{Step: 1, Role: "condition", Verb: "When on", Target: "untrusted web/chat"})
		}
		for _, condVal := range extractChainCondValuesLex(raw) {
			hops = append(hops, ExplorerHop{Step: len(hops) + 1, Role: "condition", Verb: "If", Target: strings.ReplaceAll(condVal, "_", " ")})
		}
		anti := shellcanon.AntiBypassProofs(tool, tgt)
		hops = append(hops, ExplorerHop{Step: len(hops) + 1, Role: "action", Verb: verb, Target: tgt, AntiBypass: anti})
		what := fmt.Sprintf("%s %s", verb, tgt)
		title := what
		if len(hops) > 1 {
			title = fmt.Sprintf("%s → %s", hops[0].Target, what)
		}
		return UnifiedRuleItem{
			ID: fmt.Sprintf("imp_rule_%d", idx+1), Source: "imported",
			Title: title, Sentence: fmt.Sprintf("All agents cannot %s %s in %s.", strings.ToLower(verb), tgt, space),
			Who: "All agents", What: what, Where: space, Scope: "space", HopCount: len(hops), AntiBypass: anti, Enabled: true,
			Lanes: []ExplorerLane{{Verb: verb, Target: tgt, State: "blocked", Hops: hops}},
		}, true
	}
	pred := strings.SplitN(head, "(", 2)[0]
	if pred == "" || strings.HasPrefix(pred, "active_") {
		return UnifiedRuleItem{}, false
	}
	label := strings.ReplaceAll(pred, "_", " ")
	return UnifiedRuleItem{
		ID: fmt.Sprintf("imp_rule_%d", idx+1), Source: "imported",
		Title: "Rule: " + label, Sentence: fmt.Sprintf("Enforces %s in %s.", label, space),
		Who: "All agents", What: label, Where: space, Scope: "space", HopCount: 1, Enabled: true,
		Lanes: []ExplorerLane{{Verb: "Guard", Target: pred, State: "blocked"}},
	}, true
}

func extractLastDigitsInAtomLex(atom string) string {
	var cur string
	var last string
	for i := 0; i < len(atom); i++ {
		if atom[i] >= '0' && atom[i] <= '9' {
			cur += string(atom[i])
		} else if cur != "" {
			last = cur
			cur = ""
		}
	}
	if cur != "" {
		last = cur
	}
	return last
}

func extractChainCondValuesLex(raw string) []string {
	var out []string
	rem := raw
	for {
		idx := strings.Index(rem, "chain_cond(")
		if idx < 0 {
			break
		}
		rem = rem[idx+len("chain_cond("):]
		end := strings.IndexByte(rem, ')')
		if end < 0 {
			break
		}
		if q := extractQuotedLiteralsLex(rem[:end]); len(q) >= 2 {
			out = append(out, q[1])
		}
		rem = rem[end+1:]
	}
	return out
}

func packToUnifiedItem(p PackSpec, installed bool) UnifiedRuleItem {
	title, what, sentence, blockedTgt, toolKind := p.Label, p.Summary, p.Summary, "untrusted action", "file_write"
	var hops []ExplorerHop
	switch p.ID {
	case "soul_baseline":
		title = "Protect core instructions"
		what = "Blocks edits to soul.md & AGENTS.md"
		sentence = "All agents cannot overwrite soul.md or AGENTS.md across all spaces."
		blockedTgt, toolKind = "soul.md / AGENTS.md", "file_write"
		hops = []ExplorerHop{{Step: 1, Role: "action", Verb: "Edit", Target: blockedTgt, AntiBypass: shellcanon.AntiBypassProofs(toolKind, blockedTgt)}}
	case "web_chat_shield":
		title = "Web & chat prompt shield"
		what = "Untrusted web/chat → blocks shell & secrets"
		sentence = "When triggered by untrusted web or chat content, all agents cannot run shell commands or read secrets."
		blockedTgt, toolKind = "shell & secrets", "shell"
		hops = []ExplorerHop{
			{Step: 1, Role: "condition", Verb: "When on", Target: "untrusted web/chat"},
			{Step: 2, Role: "action", Verb: "Block", Target: blockedTgt, AntiBypass: shellcanon.AntiBypassProofs(toolKind, blockedTgt)},
		}
	case "overnight_autopilot":
		title = "Safe unattended drafts"
		what = "Unattended run → blocks deletes & force-push"
		sentence = "When running unattended, all agents can save drafts but cannot delete files or force-push."
		blockedTgt, toolKind = "delete / force-push", "delete"
		hops = []ExplorerHop{
			{Step: 1, Role: "condition", Verb: "When", Target: "unattended run"},
			{Step: 2, Role: "action", Verb: "Block", Target: blockedTgt, AntiBypass: shellcanon.AntiBypassProofs(toolKind, blockedTgt)},
		}
	case "wallet_spend_guard":
		title = "Keys & spending locked"
		what = "Without approval → blocks keys & spending"
		sentence = "Without explicit owner approval, all agents cannot unlock keys or spend funds."
		blockedTgt, toolKind = "keys & spend", "door"
		hops = []ExplorerHop{
			{Step: 1, Role: "condition", Verb: "Without", Target: "approval"},
			{Step: 2, Role: "action", Verb: "Block", Target: blockedTgt, AntiBypass: shellcanon.AntiBypassProofs(toolKind, blockedTgt)},
		}
	}
	return UnifiedRuleItem{
		ID:         "pack_" + p.ID,
		Source:     "pack",
		PackID:     p.ID,
		Title:      title,
		Sentence:   sentence,
		Who:        "All agents",
		What:       what,
		Where:      "All spaces",
		Scope:      "system",
		HopCount:   max(1, len(hops)),
		AntiBypass: shellcanon.AntiBypassProofs(toolKind, blockedTgt),
		Enabled:    installed,
		Toggleable: true,
		Lanes: []ExplorerLane{
			{Verb: "Block", Target: blockedTgt, State: "blocked", Hops: hops},
		},
	}
}

func parsePipeKV(body string) map[string]string {
	m := make(map[string]string)
	for _, part := range strings.Split(body, "|") {
		if k, v, ok := strings.Cut(part, ":"); ok {
			m[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	return m
}

func verbForTool(tool string) string {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "shell":
		return "Run"
	case "file_read":
		return "Read"
	case "file_write":
		return "Edit"
	case "del", "delete":
		return "Delete"
	case "network":
		return "Visit"
	case "mcp":
		return "Tool"
	case "door":
		return "Secret"
	default:
		return "Block"
	}
}

func normalizeClauseKey(c string) string {
	s := strings.TrimSpace(c)
	if idx := strings.Index(s, ", !revoked_custom_rule("); idx > 0 {
		s = s[:idx] + "."
	}
	return s
}

func titleWord(s string) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return ""
	}
	return strings.ToUpper(t[:1]) + t[1:]
}

// BuildSubRuleCandidates converts enabled rules (both atomic building blocks and multi-hop chains)
// into SubRuleCandidates for nested @rule composition.
func BuildSubRuleCandidates(items []UnifiedRuleItem) []SubRuleCandidate {
	out := make([]SubRuleCandidate, 0, len(items))
	for _, it := range items {
		if !it.Enabled {
			continue
		}
		slug := slugifyAlphaNumLower(firstNonEmptyStr(it.PackID, it.Title))
		out = append(out, SubRuleCandidate{
			ID:     it.ID,
			Slug:   slug,
			Title:  it.Title,
			Target: it.PrimaryBlockedTarget(),
		})
	}
	return out
}

// CustomRuleCommitSpec describes one compiled custom rule ready for judge persistence.
type CustomRuleCommitSpec struct {
	RuleID        string
	Shard         string
	Scope         string
	Agent         string
	Prose         string
	RuleSet       string
	UsesRuleIDs   []string
	TemplateKind  string
	TargetPattern string
	ILangSource   string
}

// ParameterizedPackCommit describes one parameterized pack (e.g. wallet_spend_guard) ready to apply.
type ParameterizedPackCommit struct {
	Shard  string
	PackID string
	Params map[string]string
}

// ParsedRulesImport holds the deterministic import plan produced by ParseRulesImportPayload.
type ParsedRulesImport struct {
	TargetSpace       string
	RuleSetName       string
	StandaloneLawBook []byte
	EmbeddedLawBook   []byte
	PacksToApply      []string
	ParamPacks        []ParameterizedPackCommit
	CustomRules       []CustomRuleCommitSpec
}

// ComputeInstalledPacks checks which built-in packs have all their PolicyDAG rules active.
func ComputeInstalledPacks(activePolicy []string) ([]PackSpec, map[string]bool, []string) {
	packs, _ := ListPacks()
	installed := make(map[string]bool, len(packs))
	var activeIDs []string
	for _, p := range packs {
		ok := len(p.PolicyDAGRules) > 0
		for _, pr := range p.PolicyDAGRules {
			if !slices.Contains(activePolicy, pr) {
				ok = false
				break
			}
		}
		installed[p.ID] = ok
		if ok {
			activeIDs = append(activeIDs, p.ID)
		}
	}
	return packs, installed, activeIDs
}

// BuildExportRulesBundleJSON assembles an indented nektar-ruleset/v1 JSON export and safe filename.
func BuildExportRulesBundleJSON(space string, allCustom []OwnerCustomRule, activePolicy []string, rawLawBook []byte) ([]byte, string, error) {
	sp := nonEmptyOr(space, "personal")
	_, _, activePackIDs := ComputeInstalledPacks(activePolicy)
	var activeCustom []OwnerCustomRule
	var plainRules []string
	for _, cr := range FilterApplicableCustomRules(allCustom, sp) {
		if cr.Revoked {
			continue
		}
		activeCustom = append(activeCustom, cr)
		if strings.TrimSpace(cr.Prose) != "" {
			plainRules = append(plainRules, cr.Prose)
		}
	}
	bundle := RulesBundle{
		Format:      RulesBundleFormatV1,
		Name:        sp + " rule set",
		Space:       sp,
		ActivePacks: activePackIDs,
		CustomRules: activeCustom,
		PlainRules:  plainRules,
	}
	if len(rawLawBook) > 0 {
		bundle.LawBook = json.RawMessage(rawLawBook)
	}
	out, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return nil, "", err
	}
	slug := strings.NewReplacer("/", "-", "\\", "-", " ", "-").Replace(sp)
	return out, fmt.Sprintf("nektar-rules-%s.json", slug), nil
}

// ParseRulesImportPayload parses a nektar-ruleset/v1 JSON, signed nektar-lawbook/json, or plain-text rules payload.
func ParseRulesImportPayload(querySpace string, rawBody []byte, existing []OwnerCustomRule) (*ParsedRulesImport, error) {
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 {
		return nil, errors.New("empty rules import payload")
	}
	qSpace := strings.TrimSpace(querySpace)
	plan := &ParsedRulesImport{TargetSpace: nonEmptyOr(qSpace, "personal")}

	if handled, err := tryParseJSONRulesImport(qSpace, trimmed, plan, existing); handled || err != nil {
		return plan, err
	}
	return parsePlainTextRulesImport(trimmed, plan, existing)
}

func hasExistingCustomRule(existing []OwnerCustomRule, scope, shard, src string) bool {
	return slices.ContainsFunc(existing, func(r OwnerCustomRule) bool {
		return !r.Revoked && r.Scope == scope && r.TargetShard == shard && strings.TrimSpace(r.ILangSource) == strings.TrimSpace(src)
	})
}

func addImportedRuleSentence(plan *ParsedRulesImport, existing []OwnerCustomRule, defaultSpace, ruleSetName, sentence string) error {
	ev := EvaluateRuleTypeahead(TypeaheadRequest{Input: sentence, Space: defaultSpace})
	if ev.Status != "card" || ev.Card == nil || !ev.Card.ReadyToSave {
		return fmt.Errorf("could not compile rule %q", sentence)
	}
	c := ev.Card
	sh := defaultSpace
	switch {
	case c.Scope == "space" && strings.TrimSpace(c.Space) != "":
		sh = c.Space
	case c.Scope == "system":
		sh = "safety"
	}
	if c.PackID == "wallet_spend_guard" {
		plan.ParamPacks = append(plan.ParamPacks, ParameterizedPackCommit{
			Shard: sh, PackID: "wallet_spend_guard",
			Params: map[string]string{
				"agent_id":   nonEmptyOr(c.Agent, "hermes-agent"),
				"currency":   nonEmptyOr(c.Currency, "eur"),
				"max_amount": c.LimitAmount,
			},
		})
		return nil
	}
	var targets []string
	for _, t := range c.Targets {
		if t.Enabled && t.Target != "" {
			targets = append(targets, t.Target)
		}
	}
	if !hasExistingCustomRule(existing, c.Scope, sh, c.ILangSource) {
		plan.CustomRules = append(plan.CustomRules, CustomRuleCommitSpec{
			Shard: sh, Scope: c.Scope, Agent: c.Agent, Prose: sentence,
			RuleSet: ruleSetName, UsesRuleIDs: c.UsesRuleIDs,
			TemplateKind: c.TemplateKind, TargetPattern: strings.Join(targets, ", "), ILangSource: c.ILangSource,
		})
	}
	return nil
}

func tryParseJSONRulesImport(qSpace string, trimmed []byte, plan *ParsedRulesImport, existing []OwnerCustomRule) (bool, error) {
	var probe struct {
		Format      string          `json:"format"`
		Manifest    json.RawMessage `json:"manifest"`
		CustomRules json.RawMessage `json:"customRules"`
		PlainRules  json.RawMessage `json:"plainRules"`
	}
	if trimmed[0] != '{' || !json.Valid(trimmed) {
		return false, nil
	}
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return false, err
	}
	if probe.Format == "nektar-lawbook/json" || (len(probe.Manifest) > 0 && probe.Format != RulesBundleFormatV1 && len(probe.CustomRules) == 0 && len(probe.PlainRules) == 0) {
		plan.TargetSpace = qSpace
		plan.StandaloneLawBook = trimmed
		return true, nil
	}
	var bundle RulesBundle
	if err := json.Unmarshal(trimmed, &bundle); err != nil {
		return false, err
	}
	plan.TargetSpace = firstNonEmptyStr(qSpace, bundle.Space, "personal")
	plan.RuleSetName = firstNonEmptyStr(strings.TrimSpace(bundle.Name), plan.TargetSpace+" imported set")
	plan.PacksToApply = append(plan.PacksToApply, bundle.ActivePacks...)
	seenProse := appendImportedBundleCustomRules(qSpace, &bundle, plan, existing)
	for _, line := range bundle.PlainRules {
		s := strings.TrimSpace(line)
		if s == "" || seenProse[s] {
			continue
		}
		if err := addImportedRuleSentence(plan, existing, plan.TargetSpace, plan.RuleSetName, s); err != nil {
			return false, err
		}
	}
	if len(bundle.LawBook) > 0 && len(bundle.CustomRules) == 0 {
		plan.EmbeddedLawBook = bundle.LawBook
	}
	return true, nil
}

func appendImportedBundleCustomRules(qSpace string, bundle *RulesBundle, plan *ParsedRulesImport, existing []OwnerCustomRule) map[string]bool {
	seenProse := make(map[string]bool)
	for _, cr := range bundle.CustomRules {
		if cr.Revoked || strings.TrimSpace(cr.ILangSource) == "" {
			continue
		}
		sh := firstNonEmptyStr(cr.TargetShard, cr.Shard, plan.TargetSpace)
		if cr.Scope == "space" && qSpace != "" {
			sh = qSpace
		}
		if p := strings.TrimSpace(cr.Prose); p != "" {
			seenProse[p] = true
		}
		if !hasExistingCustomRule(existing, cr.Scope, sh, cr.ILangSource) {
			plan.CustomRules = append(plan.CustomRules, CustomRuleCommitSpec{
				RuleID: cr.RuleID, Shard: sh, Scope: cr.Scope, Agent: cr.Agent, Prose: cr.Prose,
				RuleSet: firstNonEmptyStr(cr.RuleSet, plan.RuleSetName), UsesRuleIDs: cr.UsesRuleIDs,
				TemplateKind: cr.TemplateKind, TargetPattern: cr.TargetPattern, ILangSource: cr.ILangSource,
			})
		}
	}
	return seenProse
}

func parsePlainTextRulesImport(trimmed []byte, plan *ParsedRulesImport, existing []OwnerCustomRule) (*ParsedRulesImport, error) {
	plan.RuleSetName = plan.TargetSpace + " imported set"
	added := 0
	for line := range strings.SplitSeq(strings.ReplaceAll(string(trimmed), "\r\n", "\n"), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "//") {
			continue
		}
		if strings.HasPrefix(s, "::BOUNDARY") || strings.HasPrefix(s, "::RULE") {
			plan.CustomRules = append(plan.CustomRules, CustomRuleCommitSpec{
				Shard: plan.TargetSpace, Scope: "space", RuleSet: plan.RuleSetName,
				TemplateKind: "ilang", TargetPattern: "imported rule", ILangSource: s,
			})
			added++
			continue
		}
		if err := addImportedRuleSentence(plan, existing, plan.TargetSpace, plan.RuleSetName, s); err != nil {
			return nil, err
		}
		added++
	}
	if added == 0 {
		return nil, errors.New("no enforceable rules found in text")
	}
	return plan, nil
}
