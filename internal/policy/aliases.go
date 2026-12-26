package policy

import (
	"strings"

	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/kryptokrates/nektar-core/guard"
)

// Re-export pure non-Mangle authz primitives available across CLI, server, and verifycore.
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

const maxCachedPolicyDAGs = 64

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
