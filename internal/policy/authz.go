package policy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/lightwebinc/bcommon/authz"

	"github.com/kryptokrates/nektar/internal/core"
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

// Principal identifies an agent or operator requesting access to a Memory resource.
type Principal struct {
	Type  string `json:"type"` // Agent | User
	ID    string `json:"id"`
	Level int64  `json:"level"`
}

// Resource identifies a Memory fragment or shard subject to PolicyDAG authorization.
type Resource struct {
	Type      string `json:"type"` // Fragment
	ID        string `json:"id"`
	Level     int64  `json:"level"`
	Shard     string `json:"shard"`
	Class     string `json:"class"`
	Distilled bool   `json:"distilled,omitempty"`
}

// PolicyCommitment commits canonically sorted Mangle PolicyDAG rules under their Merkle root (Paper §14).
type PolicyCommitment struct {
	Name string `json:"name"`
	Text string `json:"text"`
	Hash string `json:"hash"`
}

// Decision reports the fail-closed outcome of PolicyDAG authorization.
type Decision struct {
	Allow   bool     `json:"allow"`
	Reasons []string `json:"reasons,omitempty"`
}

// DecisionReceipt binds a PolicyDAG authorization decision to a LightBSV `bcommon/authz` `azr\x01` signature.
type DecisionReceipt struct {
	Request        string `json:"request"`
	PrincipalType  string `json:"principalType,omitempty"`
	PrincipalID    string `json:"principalId,omitempty"`
	Action         string `json:"action,omitempty"`
	ResourceType   string `json:"resourceType,omitempty"`
	ResourceShard  string `json:"resourceShard,omitempty"`
	ResourceID     string `json:"resourceId,omitempty"`
	PolicySetHash  string `json:"policySetHash"`
	Decision       string `json:"decision"` // Allow | Deny
	Time           int64  `json:"time"`
	IssuerPub      string `json:"issuerPub,omitempty"`
	Signature      string `json:"signature,omitempty"`
	AuthzRecordHex string `json:"authzRecordHex,omitempty"` // canonical LightBSV bcommon/authz `azr\x01` CBOR
}

// ParsePolicyDAGText splits newline-delimited Mangle PolicyDAG Horn clauses (ignoring blank lines and # / // comments).
func ParsePolicyDAGText(text string) ([]string, error) {
	var rules []string
	for line := range strings.SplitSeq(text, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "//") {
			continue
		}
		rules = append(rules, s)
	}
	if len(rules) == 0 {
		return nil, errors.New("policy: PolicyDAG text contains no Mangle rules")
	}
	return rules, nil
}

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

// MakeReceipt binds an authorization decision to an anchored PolicyCommitment with
// unambiguous structured principal/action/resource fields.
func MakeReceipt(principal Principal, action string, resource Resource, pc *PolicyCommitment, allow bool) DecisionReceipt {
	dec := "Deny"
	if allow {
		dec = "Allow"
	}
	pType := principal.Type
	if pType == "" {
		pType = "Agent"
	}
	rType := resource.Type
	if rType == "" {
		rType = "Fragment"
	}
	hash := ""
	if pc != nil {
		hash = pc.Hash
	}
	return DecisionReceipt{
		Request:       fmt.Sprintf(`%s::"%s"::%s::"%s/%s"`, pType, principal.ID, action, resource.Shard, resource.ID),
		PrincipalType: pType,
		PrincipalID:   principal.ID,
		Action:        action,
		ResourceType:  rType,
		ResourceShard: resource.Shard,
		ResourceID:    resource.ID,
		PolicySetHash: hash,
		Decision:      dec,
		Time:          time.Now().Unix(),
	}
}

// DecisionReceiptDigest computes the domain-separated, length-framed digest over a DecisionReceipt's structured fields.
func DecisionReceiptDigest(dr DecisionReceipt) []byte {
	return core.DSHA256(core.Concat(
		[]byte("nektar:policy-decision:v2"),
		core.Field([]byte(dr.PrincipalType)),
		core.Field([]byte(dr.PrincipalID)),
		core.Field([]byte(dr.Action)),
		core.Field([]byte(dr.ResourceType)),
		core.Field([]byte(dr.ResourceShard)),
		core.Field([]byte(dr.ResourceID)),
		core.Field([]byte(dr.PolicySetHash)),
		core.Field([]byte(dr.Decision)),
		core.U64LE(uint64(max(dr.Time, 0))), //nolint:gosec // G115: clamped non-negative unix timestamp
	))
}

// SignDecisionReceipt encodes and signs a canonical LightBSV `bcommon/authz.Signed` (`azr\x01`)
// decision receipt via BRC-100 `sdkwallet.Interface` (`[1, "authz decision"]` key `"receipt"`),
// binding the exact structured DecisionReceiptDigest into `Policies[0]`.
func SignDecisionReceipt(ctx context.Context, w sdkwallet.Interface, originator string, dr *DecisionReceipt) error {
	if w == nil || dr == nil {
		return errors.New("policy: wallet and decision receipt are required")
	}
	if originator == "" {
		originator = "nektar"
	}
	idRes, err := w.GetPublicKey(ctx, sdkwallet.GetPublicKeyArgs{IdentityKey: true}, originator)
	if err != nil || idRes == nil || idRes.PublicKey == nil {
		return fmt.Errorf("policy: resolve wallet identity key: %w", err)
	}
	byBytes := idRes.PublicKey.Compressed()
	subjBytes := byBytes
	if _, parsedSubj, pErr := core.ParseStrictCompressedPubKey(dr.PrincipalID); pErr == nil {
		subjBytes = parsedSubj
	}
	hall := dr.ResourceShard
	if hall == "" || len(hall) > authz.MaxHall {
		hall = "nektar"
	}
	perm := dr.Action
	if perm == "" {
		perm = "read"
	}
	if len(perm) > authz.MaxPermission {
		perm = perm[:authz.MaxPermission]
	}
	allow := dr.Decision == "Allow"
	reason := ""
	if !allow {
		reason = "policydag-deny"
	}
	ts := uint64(max(dr.Time, 1))
	commitDigest := sha256.Sum256(DecisionReceiptDigest(*dr))
	var polToken [32]byte
	if b, dErr := hex.DecodeString(dr.PolicySetHash); dErr == nil && len(b) == 32 {
		copy(polToken[:], b)
	}
	signed, err := authz.Sign(ctx, w, originator, &authz.Receipt{
		By:         byBytes,
		Org:        byBytes,
		Hall:       hall,
		Subject:    subjBytes,
		Permission: perm,
		Allow:      allow,
		Seq:        0,
		Token:      polToken,
		Policies:   [][32]byte{commitDigest},
		Time:       ts,
		Reason:     reason,
	})
	if err != nil {
		return err
	}
	dr.IssuerPub = hex.EncodeToString(byBytes)
	dr.AuthzRecordHex = hex.EncodeToString(signed.Record)
	dr.Signature = hex.EncodeToString(signed.Signature)
	return nil
}

// VerifyDecisionReceipt cryptographically verifies the embedded LightBSV `bcommon/authz.Signed`
// receipt (`azr\x01` + BRC-43 `[1, "authz decision"]` signature) and checks exact structured field binding.
func VerifyDecisionReceipt(dr DecisionReceipt) error {
	if dr.IssuerPub == "" || dr.Signature == "" || dr.AuthzRecordHex == "" {
		return errors.New("policy: unsigned authz decision receipt")
	}
	_, wantBy, err := core.ParseStrictCompressedPubKey(dr.IssuerPub)
	if err != nil {
		return fmt.Errorf("policy: invalid issuerPub: %w", err)
	}
	recBytes, err := hex.DecodeString(dr.AuthzRecordHex)
	if err != nil {
		return fmt.Errorf("policy: invalid authzRecordHex: %w", err)
	}
	sigBytes, err := hex.DecodeString(dr.Signature)
	if err != nil {
		return fmt.Errorf("policy: invalid signature hex: %w", err)
	}
	signed := &authz.Signed{Record: recBytes, Signature: sigBytes}
	verified, err := signed.Verify()
	if err != nil {
		return fmt.Errorf("policy: authz receipt verification failed: %w", err)
	}
	if !bytes.Equal(verified.By, wantBy) {
		return errors.New("policy: authz receipt signer mismatch")
	}
	if verified.Allow != (dr.Decision == "Allow") {
		return errors.New("policy: authz receipt allow mismatch")
	}
	wantCommit := sha256.Sum256(DecisionReceiptDigest(dr))
	if len(verified.Policies) != 1 || verified.Policies[0] != wantCommit {
		return errors.New("policy: authz receipt commitment mismatch")
	}
	return nil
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
			if aErr != nil {
				return false, checked, violations, fmt.Errorf("policy: evaluate level %d: %w", lvl, aErr)
			}
			checked++
			if allow {
				violations++
			}
		}
	}
	return violations == 0, checked, violations, nil
}
