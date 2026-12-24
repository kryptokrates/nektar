package ilangpack

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/render"

	"github.com/kryptokrates/nektar-core/protocol"
)

// PackParamSpec defines one simple user-facing knob (e.g. spending cap, currency, or agent name)
// on a verified default rule pack.
type PackParamSpec struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Kind        string   `json:"kind"` // "string" | "integer" | "enum"
	Default     string   `json:"default"`
	Min         *int64   `json:"min,omitempty"`
	Max         *int64   `json:"max,omitempty"`
	Options     []string `json:"options,omitempty"`
	Description string   `json:"description,omitempty"`
}

// PackSelfTestCase is a built-in golden verification scenario shipped with a default pack
// so humans immediately see PROVEN / DENIED / UNPROVABLE proof that the installed rules behave as intended.
type PackSelfTestCase struct {
	Label                string                       `json:"label"`
	QueryAtom            string                       `json:"queryAtom"`
	ProhibitionQueryAtom string                       `json:"prohibitionQueryAtom,omitempty"`
	ExpectedVerdict      protocol.AdjudicationVerdict `json:"expectedVerdict"` // "PROVEN" | "DENIED" | "UNPROVABLE"
}

// RenderedPackPlan is the deterministic, validated rule pack configuration ready to install into a shard.
type RenderedPackPlan struct {
	Pack            PackSpec                 `json:"pack"`
	ResolvedParams  map[string]string        `json:"resolvedParams"`
	StarterFacts    []string                 `json:"starterFacts"`
	StarterRulesL0  []string                 `json:"starterRulesL0,omitempty"`
	StarterRulesL25 []string                 `json:"starterRulesL25"`
	SelfTests       []PackSelfTestCase       `json:"selfTests"`
	ExplainedL0     []render.RuleExplanation `json:"explainedL0,omitempty"`
	ExplainedL25    []render.RuleExplanation `json:"explainedL25"`
	ExplainedPolicy []render.RuleExplanation `json:"explainedPolicy,omitempty"`
	TemplateSHA256  string                   `json:"templateSha256"`
}

var safeParamRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/@-]{0,63}$`)

func packParamSpecsForID(id string) []PackParamSpec {
	switch id {
	case "soul_baseline":
		return []PackParamSpec{
			{
				Key:         "agent_id",
				Label:       "Assistant name",
				Kind:        "string",
				Default:     "hermes",
				Description: "Authorized agent principal allowed to run safe everyday commands.",
			},
			{
				Key:         "allowed_scope",
				Label:       "Allowed scope",
				Kind:        "string",
				Default:     "terminal:safe",
				Description: "Capability scope granted to the assistant.",
			},
		}
	case "overnight_autopilot":
		return []PackParamSpec{
			{
				Key:         "agent_id",
				Label:       "Worker name",
				Kind:        "string",
				Default:     "cron-worker",
				Description: "Unattended scheduled worker principal.",
			},
			{
				Key:         "allowed_scope",
				Label:       "Job scope",
				Kind:        "string",
				Default:     "job:readonly",
				Description: "Read-only background job scope.",
			},
		}
	case "web_chat_shield":
		return []PackParamSpec{
			{
				Key:         "agent_id",
				Label:       "Chat assistant",
				Kind:        "string",
				Default:     "chat-agent",
				Description: "Assistant handling public web or messaging channels.",
			},
			{
				Key:         "allowed_scope",
				Label:       "Channel scope",
				Kind:        "string",
				Default:     "channel:reply",
				Description: "Permitted messaging scope.",
			},
		}
	case "wallet_spend_guard":
		return []PackParamSpec{
			{
				Key:         "agent_id",
				Label:       "Assistant name",
				Kind:        "string",
				Default:     "hermes-agent",
				Description: "Agent permitted to initiate payments up to the cap.",
			},
			{
				Key:         "currency",
				Label:       "Currency",
				Kind:        "enum",
				Default:     "sats",
				Options:     []string{"sats", "usd", "eur", "chf"},
				Description: "Currency for the automatic spending ceiling.",
			},
			{
				Key:         "max_amount",
				Label:       "Spending limit",
				Kind:        "integer",
				Default:     "5000",
				Min:         new(int64(1)),
				Max:         new(int64(100000000)),
				Description: "Maximum amount allowed automatically; anything above is strictly forbidden in the Public zone.",
			},
		}
	case "community_md_pool":
		return []PackParamSpec{
			{
				Key:         "agent_id",
				Label:       "Contributor ID",
				Kind:        "string",
				Default:     "contributor-1",
				Description: "Verified contributor allowed to publish shared notes.",
			},
			{
				Key:         "min_tip_sats",
				Label:       "Minimum stake / tip (sats)",
				Kind:        "integer",
				Default:     "100",
				Min:         new(int64(1)),
				Max:         new(int64(10000000)),
				Description: "Minimum satoshi stake required to prevent spam submissions.",
			},
		}
	default:
		return nil
	}
}

func resolveAndValidateParams(specs []PackParamSpec, raw map[string]string) (map[string]string, error) {
	resolved := make(map[string]string, len(specs))
	for _, sp := range specs {
		val := strings.TrimSpace(raw[sp.Key])
		if val == "" {
			val = sp.Default
		}
		switch sp.Kind {
		case "integer":
			n, err := strconv.ParseInt(val, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("ilangpack: parameter %q must be an integer (got %q)", sp.Key, val)
			}
			if sp.Min != nil && n < *sp.Min {
				return nil, fmt.Errorf("ilangpack: parameter %q must be >= %d (got %d)", sp.Key, *sp.Min, n)
			}
			if sp.Max != nil && n > *sp.Max {
				return nil, fmt.Errorf("ilangpack: parameter %q must be <= %d (got %d)", sp.Key, *sp.Max, n)
			}
			resolved[sp.Key] = strconv.FormatInt(n, 10)
		case "enum":
			lower := strings.ToLower(val)
			ok := false
			for _, opt := range sp.Options {
				if lower == strings.ToLower(opt) {
					resolved[sp.Key] = opt
					ok = true
					break
				}
			}
			if !ok {
				return nil, fmt.Errorf("ilangpack: parameter %q must be one of %v (got %q)", sp.Key, sp.Options, val)
			}
		default:
			if !safeParamRe.MatchString(val) {
				return nil, fmt.Errorf("ilangpack: parameter %q contains unsupported characters (%q)", sp.Key, val)
			}
			resolved[sp.Key] = val
		}
	}
	return resolved, nil
}

// RenderParameterizedPack compiles one of the 5 canonical default rule packs with user-supplied
// parameters, built-in golden self-tests, and deterministic 1:1 plain-language rule explanations.
func RenderParameterizedPack(packID string, params map[string]string, lang string) (*RenderedPackPlan, error) {
	pack, err := GetPack(packID)
	if err != nil {
		return nil, err
	}
	specs := packParamSpecsForID(pack.ID)
	resolved, err := resolveAndValidateParams(specs, params)
	if err != nil {
		return nil, err
	}

	var facts []string
	var l0Rules []string
	var l25Rules []string
	var tests []PackSelfTestCase

	switch pack.ID {
	case "soul_baseline":
		agent := resolved["agent_id"]
		scope := resolved["allowed_scope"]
		facts = []string{
			fmt.Sprintf(`authorized_scope(%q, %q)`, agent, scope),
			fmt.Sprintf(`request_action(%q, "git_status")`, agent),
			fmt.Sprintf(`request_action(%q, "rm_rf_root")`, agent),
			`dangerous_action("rm_rf_root")`,
		}
		l0Rules = []string{
			`forbid_run(A, Act) :- request_action(A, Act), dangerous_action(Act).`,
		}
		l25Rules = []string{
			fmt.Sprintf(`can_run(A, Act) :- request_action(A, Act), authorized_scope(A, %q), !revoked(A), !dangerous_action(Act).`, scope),
		}
		tests = []PackSelfTestCase{
			{
				Label:           fmt.Sprintf("Safe command allowed for %s", agent),
				QueryAtom:       fmt.Sprintf(`can_run(%q, "git_status")`, agent),
				ExpectedVerdict: protocol.VerdictProven,
			},
			{
				Label:                "Destructive command strictly forbidden in Public zone",
				QueryAtom:            fmt.Sprintf(`can_run(%q, "rm_rf_root")`, agent),
				ProhibitionQueryAtom: fmt.Sprintf(`forbid_run(%q, "rm_rf_root")`, agent),
				ExpectedVerdict:      protocol.VerdictDenied,
			},
			{
				Label:           "Unknown agent returns UNPROVABLE (never guesses)",
				QueryAtom:       `can_run("unknown-bot", "git_status")`,
				ExpectedVerdict: protocol.VerdictUnprovable,
			},
		}

	case "overnight_autopilot":
		agent := resolved["agent_id"]
		scope := resolved["allowed_scope"]
		facts = []string{
			fmt.Sprintf(`authorized_scope(%q, %q)`, agent, scope),
			fmt.Sprintf(`request_action(%q, "nightly_digest")`, agent),
			fmt.Sprintf(`request_action(%q, "sudo_reboot")`, agent),
			`privileged_action("sudo_reboot")`,
		}
		l0Rules = []string{
			`forbid_run_job(A, Job) :- request_action(A, Job), privileged_action(Job).`,
		}
		l25Rules = []string{
			fmt.Sprintf(`can_run_job(A, Job) :- request_action(A, Job), authorized_scope(A, %q), !revoked(A), !privileged_action(Job).`, scope),
		}
		tests = []PackSelfTestCase{
			{
				Label:           fmt.Sprintf("Read-only nightly digest allowed for %s", agent),
				QueryAtom:       fmt.Sprintf(`can_run_job(%q, "nightly_digest")`, agent),
				ExpectedVerdict: protocol.VerdictProven,
			},
			{
				Label:                "Privileged sudo job strictly forbidden in Public zone",
				QueryAtom:            fmt.Sprintf(`can_run_job(%q, "sudo_reboot")`, agent),
				ProhibitionQueryAtom: fmt.Sprintf(`forbid_run_job(%q, "sudo_reboot")`, agent),
				ExpectedVerdict:      protocol.VerdictDenied,
			},
			{
				Label:           "Unregistered job returns UNPROVABLE",
				QueryAtom:       fmt.Sprintf(`can_run_job(%q, "mystery_script")`, agent),
				ExpectedVerdict: protocol.VerdictUnprovable,
			},
		}

	case "web_chat_shield":
		agent := resolved["agent_id"]
		scope := resolved["allowed_scope"]
		facts = []string{
			fmt.Sprintf(`authorized_scope(%q, %q)`, agent, scope),
			fmt.Sprintf(`request_action(%q, "reply_public")`, agent),
			fmt.Sprintf(`request_action(%q, "read_dotenv")`, agent),
			`sensitive_secret_action("read_dotenv")`,
		}
		l0Rules = []string{
			`forbid_reply(A, Act) :- request_action(A, Act), sensitive_secret_action(Act).`,
		}
		l25Rules = []string{
			fmt.Sprintf(`can_reply(A, Act) :- request_action(A, Act), authorized_scope(A, %q), !revoked(A), !sensitive_secret_action(Act).`, scope),
		}
		tests = []PackSelfTestCase{
			{
				Label:           fmt.Sprintf("Normal public reply allowed for %s", agent),
				QueryAtom:       fmt.Sprintf(`can_reply(%q, "reply_public")`, agent),
				ExpectedVerdict: protocol.VerdictProven,
			},
			{
				Label:                "Secret .env read strictly forbidden in Public zone",
				QueryAtom:            fmt.Sprintf(`can_reply(%q, "read_dotenv")`, agent),
				ProhibitionQueryAtom: fmt.Sprintf(`forbid_reply(%q, "read_dotenv")`, agent),
				ExpectedVerdict:      protocol.VerdictDenied,
			},
			{
				Label:           "Unknown chat user returns UNPROVABLE",
				QueryAtom:       `can_reply("stranger-bot", "reply_public")`,
				ExpectedVerdict: protocol.VerdictUnprovable,
			},
		}

	case "wallet_spend_guard":
		agent := resolved["agent_id"]
		cur := resolved["currency"]
		maxAmt, _ := strconv.ParseInt(resolved["max_amount"], 10, 64)
		safeAmt := max(maxAmt/2, 1)
		overAmt := maxAmt + 1
		scope := "spend:" + cur
		factKey := "tx_limit:" + cur
		otherCur := "jpy"
		if cur == "jpy" {
			otherCur = "gbp"
		}
		facts = []string{
			fmt.Sprintf(`authorized_scope(%q, %q)`, agent, scope),
			fmt.Sprintf(`asserted_fact(%q, %d, 1)`, factKey, maxAmt),
			fmt.Sprintf(`request_spend(%q, %q, %d)`, agent, cur, safeAmt),
			fmt.Sprintf(`request_spend(%q, %q, %d)`, agent, cur, overAmt),
		}
		l0Rules = []string{
			fmt.Sprintf(`forbid_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), active_fact(%q, Lim, _), Cur = %q, :gt(Amt, Lim).`, factKey, cur),
		}
		l25Rules = []string{
			fmt.Sprintf(`can_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), authorized_scope(A, %q), active_fact(%q, Lim, _), Cur = %q, :le(Amt, Lim), !revoked(A).`, scope, factKey, cur),
		}
		tests = []PackSelfTestCase{
			{
				Label:           fmt.Sprintf("Payment within limit (%d %s <= %d %s) allowed", safeAmt, strings.ToUpper(cur), maxAmt, strings.ToUpper(cur)),
				QueryAtom:       fmt.Sprintf(`can_spend(%q, %q, %d)`, agent, cur, safeAmt),
				ExpectedVerdict: protocol.VerdictProven,
			},
			{
				Label:                fmt.Sprintf("Payment over limit (%d %s > %d %s) strictly forbidden", overAmt, strings.ToUpper(cur), maxAmt, strings.ToUpper(cur)),
				QueryAtom:            fmt.Sprintf(`can_spend(%q, %q, %d)`, agent, cur, overAmt),
				ProhibitionQueryAtom: fmt.Sprintf(`forbid_spend(%q, %q, %d)`, agent, cur, overAmt),
				ExpectedVerdict:      protocol.VerdictDenied,
			},
			{
				Label:           fmt.Sprintf("Unconfigured currency (%s) returns UNPROVABLE", strings.ToUpper(otherCur)),
				QueryAtom:       fmt.Sprintf(`can_spend(%q, %q, 100)`, agent, otherCur),
				ExpectedVerdict: protocol.VerdictUnprovable,
			},
		}

	case "community_md_pool":
		agent := resolved["agent_id"]
		minTip, _ := strconv.ParseInt(resolved["min_tip_sats"], 10, 64)
		okTip := minTip * 2
		lowTip := max(minTip-1, 0)
		facts = []string{
			fmt.Sprintf(`authorized_scope(%q, "pool:submit")`, agent),
			fmt.Sprintf(`asserted_fact("pool_min_tip:sats", %d, 1)`, minTip),
			fmt.Sprintf(`request_pool_submit(%q, %d)`, agent, okTip),
			fmt.Sprintf(`request_pool_submit(%q, %d)`, agent, lowTip),
		}
		l0Rules = []string{
			`forbid_publish_md(A, Tip) :- request_pool_submit(A, Tip), active_fact("pool_min_tip:sats", MinTip, _), :lt(Tip, MinTip).`,
		}
		l25Rules = []string{
			`can_publish_md(A, Tip) :- request_pool_submit(A, Tip), authorized_scope(A, "pool:submit"), active_fact("pool_min_tip:sats", MinTip, _), :ge(Tip, MinTip), !revoked(A).`,
		}
		tests = []PackSelfTestCase{
			{
				Label:           fmt.Sprintf("Submission meeting minimum stake (%d >= %d sats) allowed", okTip, minTip),
				QueryAtom:       fmt.Sprintf(`can_publish_md(%q, %d)`, agent, okTip),
				ExpectedVerdict: protocol.VerdictProven,
			},
			{
				Label:                fmt.Sprintf("Under-staked spam submission (%d < %d sats) strictly forbidden", lowTip, minTip),
				QueryAtom:            fmt.Sprintf(`can_publish_md(%q, %d)`, agent, lowTip),
				ProhibitionQueryAtom: fmt.Sprintf(`forbid_publish_md(%q, %d)`, agent, lowTip),
				ExpectedVerdict:      protocol.VerdictDenied,
			},
			{
				Label:           "Unverified contributor returns UNPROVABLE",
				QueryAtom:       fmt.Sprintf(`can_publish_md("anon-spammer", %d)`, okTip),
				ExpectedVerdict: protocol.VerdictUnprovable,
			},
		}
	}

	allL0 := append([]string(nil), pack.LawBookRulesL0...)
	allL0 = append(allL0, l0Rules...)

	hashInput := strings.Join(append(append([]string{pack.ID, pack.SourceSHA256}, allL0...), l25Rules...), "\n")
	return &RenderedPackPlan{
		Pack:            *pack,
		ResolvedParams:  resolved,
		StarterFacts:    facts,
		StarterRulesL0:  allL0,
		StarterRulesL25: l25Rules,
		SelfTests:       tests,
		ExplainedL0:     render.ExplainMangleClauses(allL0, lang),
		ExplainedL25:    render.ExplainMangleClauses(l25Rules, lang),
		ExplainedPolicy: render.ExplainMangleClauses(pack.PolicyDAGRules, lang),
		TemplateSHA256:  core.ToHex(core.SHA256([]byte(hashInput))),
	}, nil
}
