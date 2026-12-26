package ilangpack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
)

const (
	maxUniversalGroups    = 6
	maxConditionsPerGroup = 8
	maxUniversalTargets   = 8
	maxUniversalAgents    = 8
	maxRuleSecondsWindow  = 365 * 24 * 3600 * 10 // 10 years
)

var (
	universalSchemaOnce     sync.Once
	universalSchemaObj      *jsonschema.Schema
	universalSchemaResolved *jsonschema.Resolved
	universalSchemaBytes    []byte
	universalSchemaErr      error
)

func toAnySlice(vals []string) []any {
	out := make([]any, len(vals))
	for i, v := range vals {
		out[i] = v
	}
	return out
}

func boolFalseSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Not: &jsonschema.Schema{}}
}

func intMinMax(minVal, maxVal float64) (*float64, *float64) {
	mn, mx := minVal, maxVal
	return &mn, &mx
}

func intPtr(v int) *int {
	x := v
	return &x
}

func buildUniversalRuleSchema() (*jsonschema.Schema, *jsonschema.Resolved, []byte, error) {
	base, err := jsonschema.For[UniversalRuleSpec](nil)
	if err != nil {
		return nil, nil, nil, err
	}
	base.Title = "UniversalRuleSpec"
	base.Description = "Fixed-depth DNF Nektar policy rule specification (OR of AND conditionGroups). Output raw JSON only."
	base.AdditionalProperties = boolFalseSchema()
	base.PropertyOrder = []string{
		"effect", "isRule", "zone", "space", "title",
		"subjectScope", "agents", "actionScope", "classes",
		"targets", "limitAmount", "currency", "conditionGroups",
	}
	base.Required = append([]string(nil), base.PropertyOrder...)

	setEnum := func(s *jsonschema.Schema, prop string, vals []string, desc string) {
		p := s.Properties[prop]
		if p == nil {
			return
		}
		p.Type = "string"
		p.Enum = toAnySlice(vals)
		p.Description = desc
	}
	setStr := func(s *jsonschema.Schema, prop, desc string) {
		if p := s.Properties[prop]; p != nil {
			p.Type = "string"
			p.Description = desc
		}
	}

	setEnum(base, "effect", UniversalEffects, "deny blocks actions, allow permits exceptions in Context zone, require_approval holds for human sign-off")
	if p := base.Properties["isRule"]; p != nil {
		p.Description = "true if input expresses an enforceable rule/policy; false for questions or ordinary notes"
	}
	setEnum(base, "zone", UniversalZones, "context (reversible: revocable & allows Context exceptions) or public (locked irreversible Tier-0 base ban)")
	setStr(base, "space", "Memory Space slug (empty string for system-wide rule across all Spaces)")
	setStr(base, "title", "Short plain-English rule title (2-8 words)")
	setEnum(base, "subjectScope", UniversalSubjectScopes, "all_agents, specific agent harnesses, or untrusted_channels")
	if p := base.Properties["agents"]; p != nil {
		p.Description = "Lowercase agent harness names (e.g. claude, codex, hermes, cursor, gemini, openclaw); empty when subjectScope!=agent"
		p.MaxItems = intPtr(maxUniversalAgents)
	}
	setEnum(base, "actionScope", UniversalActionScopes, "all_agent_tools blocks shell, files, network, mcp, memory ops, and doors; or pick one scope")
	if p := base.Properties["classes"]; p != nil {
		p.Description = "Tool/memory classes when actionScope is tool_classes or memory_ops"
		p.MaxItems = intPtr(len(UniversalAllClasses))
		p.Items = &jsonschema.Schema{Type: "string", Enum: toAnySlice(UniversalAllClasses)}
	}
	if p := base.Properties["targets"]; p != nil {
		p.Description = "Target matchers; empty for all_agent_tools or spend rules"
		p.MaxItems = intPtr(maxUniversalTargets)
		tItem := p.Items
		if tItem != nil {
			tItem.AdditionalProperties = boolFalseSchema()
			tItem.PropertyOrder = []string{"match", "pattern", "exclusions"}
			tItem.Required = []string{"match", "pattern", "exclusions"}
			setEnum(tItem, "match", UniversalMatchModes, "wildcard, contains, prefix, or exact")
			setStr(tItem, "pattern", "Target file, command, domain, door name, or * for wildcard")
			if ex := tItem.Properties["exclusions"]; ex != nil {
				ex.Description = "Sub-patterns exempted from this match (e.g. .env.example)"
				ex.MaxItems = intPtr(8)
			}
		}
	}
	if p := base.Properties["limitAmount"]; p != nil {
		mn, mx := intMinMax(0, 1_000_000_000_000)
		p.Minimum = mn
		p.Maximum = mx
		p.Description = "Positive integer spend cap when actionScope=spend; 0 otherwise"
	}
	setEnum(base, "currency", slices.Concat([]string{""}, UniversalCurrencies), "Currency code when actionScope=spend (sats, usd, eur, chf, gbp); empty string \"\" otherwise")
	if p := base.Properties["conditionGroups"]; p != nil {
		p.Description = "OR-combined list of AND condition groups (DNF); empty array for unconditional rules"
		p.MaxItems = intPtr(maxUniversalGroups)
		gItem := p.Items
		if gItem != nil {
			gItem.AdditionalProperties = boolFalseSchema()
			gItem.PropertyOrder = []string{"all"}
			gItem.Required = []string{"all"}
			if allP := gItem.Properties["all"]; allP != nil {
				allP.Description = "AND-combined conditions that must all hold together in this group"
				allP.MaxItems = intPtr(maxConditionsPerGroup)
				cItem := allP.Items
				if cItem != nil {
					cItem.AdditionalProperties = boolFalseSchema()
					cItem.PropertyOrder = []string{"kind", "negated", "op", "field", "value", "seconds"}
					cItem.Required = []string{"kind", "negated", "op", "field", "value", "seconds"}
					setEnum(cItem, "kind", UniversalConditionKinds, "agent_age (credential age; resets on key rotation), time_window (daily HH:MM-HH:MM window), consensus_window, fragment_attr, runtime_state, or sub_rule")
					if neg := cItem.Properties["negated"]; neg != nil {
						neg.Description = "true to negate this single condition atom (NOT)"
					}
					setEnum(cItem, "op", UniversalCompareOps, "Comparison operator: ge (>=), gt (>), le (<=), lt (<), eq (=), neq (!=)")
					setEnum(cItem, "field", UniversalConditionFields, "For time_window: local|utc (empty=local); for fragment_attr: space|zone|domain|source|tainted|tag|created_age_sec; for runtime_state: untrusted_channel|quorum_signed|no_funds|unattended|git_branch|prior_call; else empty string \"\"")
					setStr(cItem, "value", "String value (e.g. 10:00-14:00 for time_window, medical, context, main, true, or sub_rule slug); empty for numeric age checks")
					if sp := cItem.Properties["seconds"]; sp != nil {
						mn, mx := intMinMax(0, maxRuleSecondsWindow)
						sp.Minimum = mn
						sp.Maximum = mx
						sp.Description = "Positive seconds for agent_age, consensus_window, or created_age_sec (e.g. 600 for 10 min); 0 otherwise"
					}
				}
			}
		}
	}

	resolved, err := base.Resolve(nil)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("ilangpack: resolve universal schema: %w", err)
	}
	raw, err := json.Marshal(base)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("ilangpack: marshal universal schema: %w", err)
	}
	return base, resolved, raw, nil
}

func loadUniversalSchema() error {
	universalSchemaOnce.Do(func() {
		universalSchemaObj, universalSchemaResolved, universalSchemaBytes, universalSchemaErr = buildUniversalRuleSchema()
	})
	return universalSchemaErr
}

// UniversalRuleJSONSchemaBytes returns the cached flat JSON Schema used for constrained decoding and UI forms.
func UniversalRuleJSONSchemaBytes() []byte {
	if err := loadUniversalSchema(); err != nil {
		return nil
	}
	return append([]byte(nil), universalSchemaBytes...)
}

// SchemaMetadata describes the UI builder options served at GET /v1/rules/schema (single source of truth).
type SchemaMetadata struct {
	Version        string          `json:"version"`
	Schema         json.RawMessage `json:"schema"`
	Effects        []string        `json:"effects"`
	Zones          []string        `json:"zones"`
	SubjectScopes  []string        `json:"subjectScopes"`
	ActionScopes   []string        `json:"actionScopes"`
	ToolClasses    []string        `json:"toolClasses"`
	MemoryOps      []string        `json:"memoryOps"`
	MatchModes     []string        `json:"matchModes"`
	ConditionKinds []string        `json:"conditionKinds"`
	CompareOps     []string        `json:"compareOps"`
	TimeZones      []string        `json:"timeZones"`
	FragmentFields []string        `json:"fragmentFields"`
	RuntimeStates  []string        `json:"runtimeStates"`
	Currencies     []string        `json:"currencies"`
}

// BuildSchemaMetadata returns the canonical schema and enum lists for the guided UI pill builder.
func BuildSchemaMetadata() (SchemaMetadata, error) {
	if err := loadUniversalSchema(); err != nil {
		return SchemaMetadata{}, err
	}
	return SchemaMetadata{
		Version:        UniversalRuleVersion,
		Schema:         json.RawMessage(append([]byte(nil), universalSchemaBytes...)),
		Effects:        append([]string(nil), UniversalEffects...),
		Zones:          append([]string(nil), UniversalZones...),
		SubjectScopes:  append([]string(nil), UniversalSubjectScopes...),
		ActionScopes:   append([]string(nil), UniversalActionScopes...),
		ToolClasses:    append([]string(nil), UniversalToolClasses...),
		MemoryOps:      append([]string(nil), UniversalMemoryOps...),
		MatchModes:     append([]string(nil), UniversalMatchModes...),
		ConditionKinds: append([]string(nil), UniversalConditionKinds...),
		CompareOps:     append([]string(nil), UniversalCompareOps...),
		TimeZones:      append([]string(nil), UniversalTimeZones...),
		FragmentFields: append([]string(nil), UniversalFragmentFields...),
		RuntimeStates:  append([]string(nil), UniversalRuntimeStates...),
		Currencies:     append([]string(nil), UniversalCurrencies...),
	}, nil
}

// ParseAndValidateUniversalRuleJSON strictly decodes raw JSON (rejecting unknown fields),
// validates against the resolved JSON Schema, and runs semantic cross-field refinement checks.
// On semantic failure it returns a 1-sentence plain-English fixHint suitable for a single local-LLM retry.
func ParseAndValidateUniversalRuleJSON(raw []byte) (UniversalRuleSpec, string, error) {
	if err := loadUniversalSchema(); err != nil {
		return UniversalRuleSpec{}, "", err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return UniversalRuleSpec{}, "Return one raw JSON object matching the rule schema.", errors.New("empty rule JSON")
	}
	var generic any
	if err := json.Unmarshal(trimmed, &generic); err != nil {
		return UniversalRuleSpec{}, "Output raw JSON only with no markdown fences or prose.", fmt.Errorf("invalid JSON: %w", err)
	}
	if err := universalSchemaResolved.Validate(generic); err != nil {
		return UniversalRuleSpec{}, "Include every required field using only allowed enum values and no extra keys.", fmt.Errorf("schema validation failed: %w", err)
	}
	var spec UniversalRuleSpec
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return UniversalRuleSpec{}, "Output only schema-defined properties.", fmt.Errorf("strict decode failed: %w", err)
	}
	return ValidateUniversalRuleSpec(spec)
}

// ValidateUniversalRuleSpec applies semantic cross-field checks (the Go equivalent of Zod .refine())
// and normalizes agent/space/target strings deterministically.
func ValidateUniversalRuleSpec(in UniversalRuleSpec) (UniversalRuleSpec, string, error) {
	if !in.IsRule {
		return UniversalRuleSpec{IsRule: false}, "", nil
	}
	out := UniversalRuleSpec{
		Effect:       strings.ToLower(strings.TrimSpace(in.Effect)),
		IsRule:       true,
		Zone:         UniversalRuleZoneName(in.Zone),
		Space:        slugifyAlphaNumLower(stripMangleMetaChars(in.Space)),
		Title:        stripMangleMetaChars(in.Title),
		SubjectScope: strings.ToLower(strings.TrimSpace(in.SubjectScope)),
		ActionScope:  strings.ToLower(strings.TrimSpace(in.ActionScope)),
		LimitAmount:  in.LimitAmount,
		Currency:     strings.ToLower(stripMangleMetaChars(in.Currency)),
	}
	if !slices.Contains(UniversalEffects, out.Effect) {
		return out, "Set effect to 'deny', 'allow', or 'require_approval'.", fmt.Errorf("invalid effect %q", out.Effect)
	}
	if !slices.Contains(UniversalSubjectScopes, out.SubjectScope) {
		return out, "Set subjectScope to 'all_agents', 'agent', or 'untrusted_channels'.", fmt.Errorf("invalid subjectScope %q", out.SubjectScope)
	}
	if !slices.Contains(UniversalActionScopes, out.ActionScope) {
		return out, "Set actionScope to 'all_agent_tools', 'tool_classes', 'memory_ops', 'doors', or 'spend'.", fmt.Errorf("invalid actionScope %q", out.ActionScope)
	}
	if out.Space == "all" || out.Space == "global" || out.Space == "system" || out.Space == "safety" {
		out.Space = ""
	}
	for _, a := range in.Agents {
		if norm := NormalizeAgentName(stripMangleMetaChars(a)); norm != "" && !slices.Contains(out.Agents, norm) {
			out.Agents = append(out.Agents, norm)
		}
	}
	if out.SubjectScope == "agent" && len(out.Agents) == 0 {
		return out, "When subjectScope is 'agent', include at least one agent name in agents (or use 'all_agents').", errors.New("subjectScope=agent requires at least one agent")
	}
	for _, c := range in.Classes {
		cl := strings.ToLower(strings.TrimSpace(c))
		if !slices.Contains(UniversalAllClasses, cl) {
			return out, "Use only valid tool or memory class names in classes.", fmt.Errorf("invalid class %q", c)
		}
		if !slices.Contains(out.Classes, cl) {
			out.Classes = append(out.Classes, cl)
		}
	}
	if out.ActionScope == "tool_classes" && len(out.Classes) == 0 {
		return out, "When actionScope is 'tool_classes', specify at least one class such as shell, file_read, file_write, network, or mcp.", errors.New("actionScope=tool_classes requires classes")
	}
	if out.ActionScope == "memory_ops" && len(out.Classes) == 0 {
		out.Classes = []string{"memory_read", "memory_write", "memory_export"}
	}
	for _, t := range in.Targets {
		m := strings.ToLower(strings.TrimSpace(t.Match))
		if !slices.Contains(UniversalMatchModes, m) {
			return out, "Set each target match to 'wildcard', 'contains', 'prefix', or 'exact'.", fmt.Errorf("invalid target match %q", t.Match)
		}
		pat := stripMangleMetaChars(t.Pattern)
		if m == "wildcard" && pat == "" {
			pat = "*"
		}
		if m != "wildcard" && pat == "" {
			return out, "Provide a non-empty pattern when target match is not 'wildcard'.", errors.New("empty non-wildcard target pattern")
		}
		var excls []string
		for _, ex := range t.Exclusions {
			if clean := stripMangleMetaChars(ex); clean != "" && !slices.Contains(excls, clean) {
				excls = append(excls, clean)
			}
		}
		out.Targets = append(out.Targets, UniversalTargetMatch{Match: m, Pattern: pat, Exclusions: excls})
	}
	if out.ActionScope == "spend" {
		if out.LimitAmount <= 0 {
			return out, "When actionScope is 'spend', set limitAmount to a positive integer.", errors.New("spend rule requires limitAmount > 0")
		}
		if out.Currency == "" {
			out.Currency = "sats"
		} else if !slices.Contains(UniversalCurrencies, out.Currency) {
			return out, "Set currency to 'sats', 'usd', 'eur', 'chf', or 'gbp'.", fmt.Errorf("invalid currency %q", out.Currency)
		}
	} else if out.Currency != "" && !slices.Contains(UniversalCurrencies, out.Currency) {
		return out, "Leave currency empty unless actionScope is 'spend' (sats, usd, eur, chf, or gbp).", fmt.Errorf("invalid currency %q", out.Currency)
	}
	if len(out.Targets) == 0 && out.ActionScope != "spend" {
		out.Targets = []UniversalTargetMatch{{Match: "wildcard", Pattern: "*"}}
	}
	for gi, g := range in.ConditionGroups {
		if len(g.All) == 0 {
			continue
		}
		var normAll []UniversalCondition
		for ci, c := range g.All {
			nc, hint, err := validateSingleCondition(c)
			if err != nil {
				return out, hint, fmt.Errorf("conditionGroups[%d].all[%d]: %w", gi, ci, err)
			}
			normAll = append(normAll, nc)
		}
		out.ConditionGroups = append(out.ConditionGroups, UniversalConditionGroup{All: normAll})
	}
	if out.Title == "" {
		out.Title = buildUniversalRuleTitle(out)
	}
	return out, "", nil
}

func validateSingleCondition(c UniversalCondition) (UniversalCondition, string, error) {
	nc := UniversalCondition{
		Kind:    strings.ToLower(strings.TrimSpace(c.Kind)),
		Negated: c.Negated,
		Op:      strings.ToLower(strings.TrimSpace(c.Op)),
		Field:   strings.ToLower(stripMangleMetaChars(c.Field)),
		Value:   stripMangleMetaChars(c.Value),
		Seconds: c.Seconds,
	}
	if !slices.Contains(UniversalConditionKinds, nc.Kind) {
		return nc, "Set condition kind to 'agent_age', 'time_window', 'consensus_window', 'fragment_attr', 'runtime_state', or 'sub_rule'.", fmt.Errorf("invalid kind %q", c.Kind)
	}
	if !slices.Contains(UniversalCompareOps, nc.Op) {
		return nc, "Set condition op to 'ge', 'gt', 'le', 'lt', 'eq', or 'neq'.", fmt.Errorf("invalid op %q", c.Op)
	}
	switch nc.Kind {
	case "agent_age", "consensus_window":
		if nc.Field != "" {
			return nc, fmt.Sprintf("When condition kind is '%s', leave field empty (\"\").", nc.Kind), fmt.Errorf("%s must have empty field, got %q", nc.Kind, nc.Field)
		}
		if nc.Seconds <= 0 || nc.Seconds > maxRuleSecondsWindow {
			return nc, fmt.Sprintf("When condition kind is '%s', set seconds to a positive integer (for example 600 for 10 minutes).", nc.Kind), fmt.Errorf("%s requires seconds > 0", nc.Kind)
		}
	case "time_window":
		if nc.Field != "" && !slices.Contains(UniversalTimeZones, nc.Field) {
			return nc, "For time_window, set field to 'local' (or empty string \"\") or 'utc'.", fmt.Errorf("invalid time_window field %q", nc.Field)
		}
		if nc.Op != "eq" && nc.Op != "neq" {
			return nc, "For time_window, set op to 'eq' (inside window) or 'neq' (outside window).", fmt.Errorf("invalid time_window op %q", nc.Op)
		}
		startMin, endMin, normVal, ok := ParseTimeWindowValue(nc.Value)
		if !ok || startMin == endMin {
			return nc, "For time_window, set value to a 24h range like '10:00-14:00' or '22:00-06:00' (start and end must differ).", fmt.Errorf("invalid time_window value %q", nc.Value)
		}
		nc.Value = normVal
		nc.Seconds = 0
	case "fragment_attr":
		if !slices.Contains(UniversalFragmentFields, nc.Field) {
			return nc, "For fragment_attr, set field to space, zone, domain, source, tainted, tag, or created_age_sec.", fmt.Errorf("invalid fragment field %q", nc.Field)
		}
		if nc.Field == "created_age_sec" {
			if nc.Seconds <= 0 || nc.Seconds > maxRuleSecondsWindow {
				return nc, "When fragment_attr field is 'created_age_sec', set seconds to a positive integer.", errors.New("created_age_sec requires seconds > 0")
			}
		} else if nc.Value == "" {
			return nc, fmt.Sprintf("When fragment_attr field is '%s', set value to a non-empty string.", nc.Field), errors.New("fragment_attr requires value")
		}
	case "runtime_state":
		if !slices.Contains(UniversalRuntimeStates, nc.Field) {
			return nc, "For runtime_state, set field to untrusted_channel, quorum_signed, no_funds, unattended, git_branch, or prior_call.", fmt.Errorf("invalid runtime state %q", nc.Field)
		}
		if (nc.Field == "git_branch" || nc.Field == "prior_call") && nc.Value == "" {
			return nc, fmt.Sprintf("When runtime_state field is '%s', set value to the branch name or prior tool/target.", nc.Field), errors.New("runtime_state requires value")
		}
	case "sub_rule":
		if nc.Field != "" {
			return nc, "When condition kind is 'sub_rule', leave field empty (\"\") and put the rule slug in value.", fmt.Errorf("sub_rule must have empty field, got %q", nc.Field)
		}
		slug := slugifyAlphaNumLower(nc.Value)
		if slug == "" {
			return nc, "When condition kind is 'sub_rule', set value to the referenced rule slug (for example 'is-risky-bot').", errors.New("sub_rule requires non-empty value slug")
		}
		nc.Value = strings.ReplaceAll(slug, "-", "_")
	}
	return nc, "", nil
}

func buildUniversalRuleTitle(spec UniversalRuleSpec) string {
	act := "Block"
	if spec.Effect == "allow" {
		act = "Allow"
	} else if spec.Effect == "require_approval" {
		act = "Require approval for"
	}
	subj := "all agents"
	if spec.SubjectScope == "agent" && len(spec.Agents) > 0 {
		subj = strings.Join(spec.Agents, "/")
	} else if spec.SubjectScope == "untrusted_channels" {
		subj = "untrusted channels"
	}
	what := spec.ActionScope
	switch spec.ActionScope {
	case "all_agent_tools":
		what = "all tool calls"
	case "tool_classes":
		what = strings.Join(spec.Classes, ", ")
	case "memory_ops":
		what = strings.Join(spec.Classes, ", ")
	case "doors":
		what = "secret doors"
	case "spend":
		what = fmt.Sprintf("spend > %d %s", spec.LimitAmount, spec.Currency)
	}
	return fmt.Sprintf("%s %s (%s)", act, what, subj)
}
