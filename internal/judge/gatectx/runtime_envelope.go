package gatectx

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/lattice"
)

// NodeClockTruthNoteSuffix discloses operator node-clock attestation for request_unix/time-window proofs.
const NodeClockTruthNoteSuffix = " Time-window facts (`request_unix`, `request_local_minute`, `request_utc_minute`) are operator node-clock attested at adjudication time and sealed inside InputDigest."

// BaselineGovernancePublicFacts seeds Public-zone untrusted channels and protected brain paths.
var BaselineGovernancePublicFacts = []string{
	`untrusted_channel("web")`,
	`untrusted_channel("telegram")`,
	`untrusted_channel("discord")`,
	`untrusted_channel("slack")`,
	`untrusted_channel("whatsapp")`,
	`untrusted_channel("cron")`,
	`untrusted_channel("autopilot")`,
	`untrusted_channel("untrusted")`,
	`untrusted_channel("external")`,
	`untrusted_channel("import")`,
	`protected_brain_path("soul/soul.md")`,
	`protected_brain_path("soul/agent.md")`,
	`protected_brain_path("BRAIN.md")`,
	`protected_brain_path("AGENTS.md")`,
	`protected_brain_path("CLAUDE.md")`,
	`protected_brain_path("GEMINI.md")`,
	`protected_brain_path(".cursorrules")`,
	`protected_brain_path("MEMORY.md")`,
	`protected_brain_path("memory/MEMORY.md")`,
}

// BaselineGovernancePublicRules enforces base Public-zone bans across memory writes, unseals, exports, and revoked actors.
var BaselineGovernancePublicRules = []string{
	`forbid_memory_op("write", Actor, Space, Target) :- req_memory_op("write", Actor, Space, Target), untrusted_channel(Actor), protected_brain_path(Target).`,
	`forbid_memory_op("unseal", Actor, Space, Target) :- req_memory_op("unseal", Actor, Space, Target), untrusted_channel(Actor).`,
	`forbid_memory_op("export", Actor, Space, Target) :- req_memory_op("export", Actor, Space, Target), untrusted_channel(Actor).`,
	`forbid_memory_op(Op, Actor, Space, Target) :- req_memory_op(Op, Actor, Space, Target), revoked(Actor).`,
	`allow_write(Actor, Space, Target) :- req_memory_op("write", Actor, Space, Target), !forbid_memory_op("write", Actor, Space, Target).`,
	`allow_unseal(Actor, Space, Target) :- req_memory_op("unseal", Actor, Space, Target), !forbid_memory_op("unseal", Actor, Space, Target).`,
	`allow_export(Actor, Space, Target) :- req_memory_op("export", Actor, Space, Target), !forbid_memory_op("export", Actor, Space, Target).`,
}

// RuntimeEnvInput carries authenticated server-side attributes for runtime fact projection.
type RuntimeEnvInput struct {
	Shard                     string
	IssuerPubHex              string
	AuthenticatedCallerPubHex string
	AuthenticatedDockClient   string
	RequireExplicitKeyRing    bool
	HasExplicitKeyRing        bool
	BoundHarness              string
	IssuedAtFallback          int64
	NowUnix                   int64
	KeyRing                   *lattice.KeyRing
}

// BuildServerRuntimeFacts emits authoritative ground atoms (`request_unix`, `agent`,
// `agent_principal_type`) strictly from authenticated server context and verified KeyRing /
// AccessPass records — never from caller-supplied QueryFacts or headers.
func BuildServerRuntimeFacts(in RuntimeEnvInput) []string {
	var facts []string
	if in.NowUnix > 0 {
		t := time.Unix(in.NowUnix, 0)
		localMin := t.Local().Hour()*60 + t.Local().Minute()
		utcMin := t.UTC().Hour()*60 + t.UTC().Minute()
		facts = append(facts,
			fmt.Sprintf("request_unix(%d)", in.NowUnix),
			fmt.Sprintf("request_local_minute(%d)", localMin),
			fmt.Sprintf("request_utc_minute(%d)", utcMin),
		)
	}
	pub := ""
	issuedAt := in.IssuedAtFallback
	tier := 0
	if in.KeyRing != nil {
		pub = strings.ToLower(strings.TrimSpace(in.KeyRing.Scope.PrincipalPubHex))
		if in.KeyRing.Scope.IssuedAt > 0 {
			issuedAt = in.KeyRing.Scope.IssuedAt
		}
		tier = KeyRingMaxTier(in.KeyRing, in.Shard)
	}
	if authPub := strings.ToLower(strings.TrimSpace(in.AuthenticatedCallerPubHex)); authPub != "" && pub == "" {
		pub = authPub
	}
	if in.AuthenticatedCallerPubHex != "" && !in.HasExplicitKeyRing {
		agentPub := strings.ToLower(strings.TrimSpace(in.AuthenticatedCallerPubHex))
		facts = append(facts,
			fmt.Sprintf("agent(%s, %s, %d, %d)", strconv.Quote(agentPub), strconv.Quote(in.BoundHarness), issuedAt, tier),
			fmt.Sprintf(`agent_principal_type(%s, "Agent")`, strconv.Quote(agentPub)),
		)
		return facts
	}
	isNodeOwner := !in.RequireExplicitKeyRing && !in.HasExplicitKeyRing && strings.TrimSpace(in.AuthenticatedDockClient) == "" &&
		(pub == "" || strings.EqualFold(pub, in.IssuerPubHex))
	if isNodeOwner {
		facts = append(facts,
			`agent("owner", "owner", 0, 100)`,
			`agent_principal_type("owner", "Owner")`,
		)
		if pub != "" && pub != "owner" {
			facts = append(facts,
				fmt.Sprintf(`agent(%s, "owner", %d, 100)`, strconv.Quote(pub), issuedAt),
				fmt.Sprintf(`agent_principal_type(%s, "Owner")`, strconv.Quote(pub)),
			)
		}
		return facts
	}
	if pub != "" {
		facts = append(facts,
			fmt.Sprintf("agent(%s, %s, %d, %d)", strconv.Quote(pub), strconv.Quote(in.BoundHarness), issuedAt, tier),
			fmt.Sprintf(`agent_principal_type(%s, "Agent")`, strconv.Quote(pub)),
		)
	}
	if in.BoundHarness != "" && in.BoundHarness != pub && !strings.EqualFold(in.BoundHarness, "owner") {
		facts = append(facts,
			fmt.Sprintf("agent(%s, %s, %d, %d)", strconv.Quote(in.BoundHarness), strconv.Quote(in.BoundHarness), issuedAt, tier),
			fmt.Sprintf(`agent_principal_type(%s, "Agent")`, strconv.Quote(in.BoundHarness)),
		)
	}
	return facts
}

// KeyRingMaxTier returns the highest tier granted in kr for shard.
func KeyRingMaxTier(kr *lattice.KeyRing, shard string) int {
	maxTier := 0
	if kr == nil {
		return 0
	}
	for _, g := range kr.Scope.Grants {
		if shard != "" && g.Shard != shard {
			continue
		}
		for _, t := range g.AllowedTiers {
			if t > maxTier {
				maxTier = t
			}
		}
	}
	return maxTier
}

// RulesUseRuntimeEnvelope reports whether any compiled rule references server-injected runtime envelope predicates.
func RulesUseRuntimeEnvelope(rulesByTier map[int][]string) bool {
	for _, rules := range rulesByTier {
		for _, r := range rules {
			if strings.Contains(r, "request_unix(") || strings.Contains(r, "request_local_minute(") || strings.Contains(r, "request_utc_minute(") || strings.Contains(r, "agent(") || strings.Contains(r, "agent_principal_type(") {
				return true
			}
		}
	}
	return false
}

// AppendUniqueFacts appends atoms from add not already present in dst without mutating dst.
func AppendUniqueFacts(dst, add []string) []string {
	out := append([]string(nil), dst...)
	for _, a := range add {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// FilterCallerEnvSpoofFacts strips caller-supplied request_unix/agent/agent_principal_type atoms.
func FilterCallerEnvSpoofFacts(facts []string) []string {
	out := make([]string, 0, len(facts))
	for _, a := range facts {
		if strings.HasPrefix(a, "request_unix(") || strings.HasPrefix(a, "request_local_minute(") || strings.HasPrefix(a, "request_utc_minute(") || strings.HasPrefix(a, "agent(") || strings.HasPrefix(a, "agent_principal_type(") {
			continue
		}
		out = append(out, a)
	}
	return out
}

// IsSafeCustomRuleID reports whether id uses only safe ASCII rule identifier characters.
func IsSafeCustomRuleID(id string) bool {
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
