package policy

import (
	"fmt"
	"strconv"
	"strings"

	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/kryptokrates/nektar-core/guard"
)

// Re-export pure non-Mangle authz primitives available in both full and nektar_lite WASM builds.
type (
	Principal        = guard.Principal
	Resource         = guard.Resource
	PolicyCommitment = guard.PolicyCommitment
	Decision         = guard.Decision
	DecisionReceipt  = guard.DecisionReceipt
)

var (
	DecisionReceiptDigest = guard.DecisionReceiptDigest
	ParsePolicyDAGText    = guard.ParsePolicyDAGText
	VerifyDecisionReceipt = guard.VerifyDecisionReceipt
	MakeReceipt           = guard.MakeReceipt
)

const (
	maxCachedPolicyDAGs   = 64
	maxLevelIsolationSpan = 10000
)

var (
	policyDAGCache, _       = lru.New[string, *PolicyDAG](maxCachedPolicyDAGs)
	canonicalPolicyCache, _ = lru.New[string, PolicyCommitment](maxCachedPolicyDAGs)
)

// DefaultPolicySet is the canonical text form of DefaultPolicyDAGRules (Paper §14).
var DefaultPolicySet = strings.Join(DefaultPolicyDAGRules, "\n")

// CompilePolicyDAGText compiles and caches a Mangle PolicyDAG from newline-delimited rule text.
func CompilePolicyDAGText(policyText string) (*PolicyDAG, error) {
	key := strings.TrimSpace(policyText)
	if key == "" {
		key = DefaultPolicySet
	}
	if policyDAGCache != nil {
		if cached, ok := policyDAGCache.Get(key); ok {
			return cached, nil
		}
	}
	rules, err := ParsePolicyDAGText(key)
	if err != nil {
		return nil, err
	}
	dag, err := CompilePolicyDAG(rules)
	if err != nil {
		return nil, err
	}
	if policyDAGCache != nil {
		policyDAGCache.Add(key, dag)
	}
	return dag, nil
}

// Canonicalize validates, canonically sorts, and Merkle-commits a Mangle PolicyDAG text document (Paper §14).
func Canonicalize(name, text string) (*PolicyCommitment, error) {
	cacheKey := name + "\x00" + text
	if canonicalPolicyCache != nil {
		if cached, ok := canonicalPolicyCache.Get(cacheKey); ok {
			cp := cached
			return &cp, nil
		}
	}
	dag, err := CompilePolicyDAGText(text)
	if err != nil {
		return nil, err
	}
	canon := strings.Join(dag.Rules(), "\n")
	out := PolicyCommitment{
		Name: name,
		Text: canon,
		Hash: dag.RootHex(),
	}
	if canonicalPolicyCache != nil {
		canonicalPolicyCache.Add(cacheKey, out)
	}
	return &out, nil
}

// Authorize evaluates a Mangle PolicyDAG text document on (principal, action, resource).
func Authorize(policyText string, principal Principal, action string, resource Resource) (Decision, error) {
	return AuthorizeWithContextMap(policyText, principal, action, resource, nil)
}

// AuthorizeWithContextMap evaluates a Mangle PolicyDAG text document with optional string context attributes.
func AuthorizeWithContextMap(
	policyText string,
	principal Principal,
	action string,
	resource Resource,
	ctxAttrs map[string]string,
) (Decision, error) {
	dag, err := CompilePolicyDAGText(policyText)
	if err != nil {
		return Decision{Allow: false}, err
	}
	allow, err := dag.AuthorizeWithContext(principal, action, resource, ctxAttrs)
	if err != nil {
		return Decision{Allow: false}, err
	}
	if !allow {
		return Decision{Allow: false, Reasons: []string{"mangle-policy-dag-deny"}}, nil
	}
	return Decision{Allow: true}, nil
}

// AuthorizeSell evaluates Action="sell" under fail-closed PolicyDAG rules enforcing resource.Distilled == true
// and blocking private code-*/repo-* shards unless explicit operator allowRawOverride is supplied.
func AuthorizeSell(policyText string, principal Principal, resource Resource, allowRawOverride bool) (Decision, error) {
	if !allowRawOverride {
		sh := strings.ToLower(strings.TrimSpace(resource.Shard))
		if strings.HasPrefix(sh, "code-") || strings.HasPrefix(sh, "repo-") {
			return Decision{Allow: false, Reasons: []string{"private-code-shard-sell-forbidden"}}, nil
		}
	}
	ctxAttrs := map[string]string{
		"allowRawOverride": strconv.FormatBool(allowRawOverride),
	}
	return AuthorizeWithContextMap(policyText, principal, "sell", resource, ctxAttrs)
}

// ProveLevelIsolation verifies structural level dominance via ProvePolicyDAGLevelIsolation
// and sweeps [minLevel, fragmentLevel) across read/disclose probes to prove no lower-clearance
// principal can derive access to fragmentLevel (Paper §14).
func ProveLevelIsolation(policyText string, minLevel, fragmentLevel int64) (ok bool, checked, violations int, err error) {
	if minLevel >= fragmentLevel {
		return false, 0, 0, fmt.Errorf("policy: invalid level isolation range [%d, %d)", minLevel, fragmentLevel)
	}
	if fragmentLevel-minLevel > maxLevelIsolationSpan {
		return false, 0, 0, fmt.Errorf("policy: level isolation span %d exceeds max %d", fragmentLevel-minLevel, maxLevelIsolationSpan)
	}
	dag, err := CompilePolicyDAGText(policyText)
	if err != nil {
		return false, 0, 0, err
	}
	if isoErr := ProvePolicyDAGLevelIsolation(dag); isoErr != nil {
		violations++
	}
	res := Resource{
		Type:      "Fragment",
		ID:        "f",
		Level:     fragmentLevel,
		Shard:     "s",
		Class:     "c",
		Distilled: true,
	}
	for lvl := minLevel; lvl < fragmentLevel; lvl++ {
		pr := Principal{Type: "Agent", ID: "probe", Level: lvl}
		for _, act := range []string{"read", "disclose"} {
			allow, aErr := dag.Authorize(pr, act, res)
			checked++
			if aErr != nil {
				return false, checked, violations, aErr
			}
			if allow {
				violations++
			}
		}
	}
	return violations == 0, checked, violations, nil
}
