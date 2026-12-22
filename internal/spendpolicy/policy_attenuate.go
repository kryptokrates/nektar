package spendpolicy

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// Supersedes reports whether `candidate` is strictly greater than `current` under BRC-181 §9's
// total order `(issued_at, nonce)` (integer issued_at first, then byte-wise lowercase hex nonce).
func Supersedes(candidate, current PolicyRecord) bool {
	if candidate.IssuedAt != current.IssuedAt {
		return candidate.IssuedAt > current.IssuedAt
	}
	return candidate.Nonce > current.Nonce
}

// ValidateChildPolicy enforces BRC-181 §3.5 signed delegation attenuation invariants across all 24 fields.
func ValidateChildPolicy(parent, child PolicyRecord, maxSupportedDepth int64) error {
	if err := parent.Validate(); err != nil {
		return fmt.Errorf("%w: invalid parent policy: %w", ErrDelegationDenied, err)
	}
	if err := child.Validate(); err != nil {
		return fmt.Errorf("%w: invalid child policy: %w", ErrDelegationDenied, err)
	}
	if !parent.CanCreateChildren {
		return fmt.Errorf("%w: parent policy forbids creating children (can_create_children=false)", ErrDelegationDenied)
	}
	if child.AccountID != parent.AccountID {
		return fmt.Errorf("%w: child account_id %d must match parent account_id %d", ErrDelegationDenied, child.AccountID, parent.AccountID)
	}
	if child.DelegationDepth <= parent.DelegationDepth {
		return fmt.Errorf("%w: child delegation_depth %d must exceed parent depth %d", ErrDelegationDenied, child.DelegationDepth, parent.DelegationDepth)
	}
	if maxSupportedDepth > 0 && child.CanCreateChildren && child.DelegationDepth >= maxSupportedDepth {
		return fmt.Errorf("%w: child at depth %d cannot delegate further (max=%d)", ErrDelegationDenied, child.DelegationDepth, maxSupportedDepth)
	}
	if child.TotalBudget > parent.ChildBudgetCeiling {
		return fmt.Errorf("%w: child total_budget %d exceeds parent child_budget_ceiling %d", ErrDelegationDenied, child.TotalBudget, parent.ChildBudgetCeiling)
	}
	if child.TotalBudget > parent.TotalBudget {
		return fmt.Errorf("%w: child total_budget %d exceeds parent total_budget %d", ErrDelegationDenied, child.TotalBudget, parent.TotalBudget)
	}
	if child.ChildBudgetCeiling > parent.ChildBudgetCeiling || child.ChildBudgetCeiling > child.TotalBudget {
		return fmt.Errorf("%w: child child_budget_ceiling %d exceeds allowed bound (parent=%d, child_total=%d)",
			ErrDelegationDenied, child.ChildBudgetCeiling, parent.ChildBudgetCeiling, child.TotalBudget)
	}
	if child.PerTxCap > parent.PerTxCap {
		return fmt.Errorf("%w: child per_tx_cap %d exceeds parent per_tx_cap %d", ErrDelegationDenied, child.PerTxCap, parent.PerTxCap)
	}
	if child.MaxFee > parent.MaxFee {
		return fmt.Errorf("%w: child max_fee %d exceeds parent max_fee %d", ErrDelegationDenied, child.MaxFee, parent.MaxFee)
	}
	// Period & rate limits cannot be widened (window cannot shrink unless cap/limit shrinks proportionally; reject strictly weaker bounds).
	if parent.PeriodCap > 0 {
		if child.PeriodCap == 0 || child.PeriodCap > parent.PeriodCap {
			return fmt.Errorf("%w: child period_cap %d widens parent period_cap %d", ErrDelegationDenied, child.PeriodCap, parent.PeriodCap)
		}
		if child.PeriodWindowS < parent.PeriodWindowS {
			return fmt.Errorf("%w: child period_window_s %d shorter than parent period_window_s %d", ErrDelegationDenied, child.PeriodWindowS, parent.PeriodWindowS)
		}
	}
	if parent.RateLimit > 0 {
		if child.RateLimit == 0 || child.RateLimit > parent.RateLimit {
			return fmt.Errorf("%w: child rate_limit %d widens parent rate_limit %d", ErrDelegationDenied, child.RateLimit, parent.RateLimit)
		}
		if child.RateWindowS < parent.RateWindowS {
			return fmt.Errorf("%w: child rate_window_s %d shorter than parent rate_window_s %d", ErrDelegationDenied, child.RateWindowS, parent.RateWindowS)
		}
	}
	// Expiry cannot extend past parent expiry (0 means no expiry).
	if parent.ExpiryEpoch > 0 && (child.ExpiryEpoch == 0 || child.ExpiryEpoch > parent.ExpiryEpoch) {
		return fmt.Errorf("%w: child expiry_epoch %d exceeds parent expiry_epoch %d", ErrDelegationDenied, child.ExpiryEpoch, parent.ExpiryEpoch)
	}
	// Circuit breakers cannot be disabled or loosened.
	if parent.CBBurstPerS > 0 && (child.CBBurstPerS == 0 || child.CBBurstPerS > parent.CBBurstPerS) {
		return fmt.Errorf("%w: child cb_burst_per_s %d loosens parent cb_burst_per_s %d", ErrDelegationDenied, child.CBBurstPerS, parent.CBBurstPerS)
	}
	if parent.CBMaxNewDests > 0 && (child.CBMaxNewDests == 0 || child.CBMaxNewDests > parent.CBMaxNewDests) {
		return fmt.Errorf("%w: child cb_max_new_dests %d loosens parent cb_max_new_dests %d", ErrDelegationDenied, child.CBMaxNewDests, parent.CBMaxNewDests)
	}
	// Escalation flags cannot be downgraded from true -> false.
	if parent.EscalateOverPerTx && !child.EscalateOverPerTx {
		return fmt.Errorf("%w: child cannot disable escalate_over_per_tx", ErrDelegationDenied)
	}
	if parent.EscalateOffAllowlist && !child.EscalateOffAllowlist {
		return fmt.Errorf("%w: child cannot disable escalate_off_allowlist", ErrDelegationDenied)
	}
	// Destination allowlist and dest_caps must be monotonic subsets.
	parentAllow := make(map[string]bool, len(parent.DestAllowlist))
	for _, d := range parent.DestAllowlist {
		parentAllow[d] = true
	}
	parentCaps := make(map[string]int64, len(parent.DestCaps))
	for _, dc := range parent.DestCaps {
		parentCaps[dc.Dest] = dc.Cap
	}
	parentRestricted := len(parent.DestAllowlist) > 0 || len(parent.DestCaps) > 0
	if parentRestricted && len(child.DestAllowlist) == 0 && len(child.DestCaps) == 0 {
		return fmt.Errorf("%w: child cannot clear parent destination restrictions", ErrDelegationDenied)
	}
	for _, d := range child.DestAllowlist {
		if parentRestricted {
			if !parentAllow[d] {
				if _, capped := parentCaps[d]; capped {
					return fmt.Errorf("%w: child cannot promote capped destination %s to dest_allowlist", ErrDelegationDenied, d)
				}
				return fmt.Errorf("%w: child dest_allowlist adds unauthorized destination %s", ErrDelegationDenied, d)
			}
		}
	}
	for _, dc := range child.DestCaps {
		if pCap, hasCap := parentCaps[dc.Dest]; hasCap {
			if dc.Cap > pCap {
				return fmt.Errorf("%w: child dest_caps[%s]=%d exceeds parent cap %d", ErrDelegationDenied, dc.Dest, dc.Cap, pCap)
			}
		} else if parentRestricted && !parentAllow[dc.Dest] {
			return fmt.Errorf("%w: child dest_caps adds unauthorized destination %s", ErrDelegationDenied, dc.Dest)
		}
	}
	return nil
}

// PolicyChangeSummary describes added/removed destinations and widened bounds for BRC-181 §8 signing review.
type PolicyChangeSummary struct {
	AddedDestinations   []string `json:"addedDestinations,omitempty"`
	RemovedDestinations []string `json:"removedDestinations,omitempty"`
	WidenedBounds       []string `json:"widenedBounds,omitempty"`
}

// DiffPolicyChanges computes the BRC-181 §8 supersession review diff between prior and candidate policies.
func DiffPolicyChanges(prev, next PolicyRecord) PolicyChangeSummary {
	var out PolicyChangeSummary
	prevAllow := make(map[string]bool, len(prev.DestAllowlist))
	for _, d := range prev.DestAllowlist {
		prevAllow[d] = true
	}
	prevCaps := make(map[string]int64, len(prev.DestCaps))
	for _, dc := range prev.DestCaps {
		prevCaps[dc.Dest] = dc.Cap
	}
	nextAll := make(map[string]bool, len(next.DestAllowlist)+len(next.DestCaps))
	for _, d := range next.DestAllowlist {
		nextAll[d] = true
		if !prevAllow[d] {
			if _, wasCapped := prevCaps[d]; wasCapped {
				out.WidenedBounds = append(out.WidenedBounds, fmt.Sprintf("destination %s promoted from dest_caps to dest_allowlist", d))
			} else {
				out.AddedDestinations = append(out.AddedDestinations, d)
			}
		}
	}
	for _, dc := range next.DestCaps {
		nextAll[dc.Dest] = true
		if !prevAllow[dc.Dest] {
			if prevC, ok := prevCaps[dc.Dest]; !ok {
				out.AddedDestinations = append(out.AddedDestinations, fmt.Sprintf("%s (cap=%d)", dc.Dest, dc.Cap))
			} else if dc.Cap > prevC {
				out.WidenedBounds = append(out.WidenedBounds, fmt.Sprintf("dest_caps[%s]: %d -> %d", dc.Dest, prevC, dc.Cap))
			}
		}
	}
	for d := range prevAllow {
		if !nextAll[d] {
			out.RemovedDestinations = append(out.RemovedDestinations, d)
		}
	}
	for d := range prevCaps {
		if !nextAll[d] {
			out.RemovedDestinations = append(out.RemovedDestinations, d)
		}
	}
	if next.PerTxCap > prev.PerTxCap {
		out.WidenedBounds = append(out.WidenedBounds, fmt.Sprintf("per_tx_cap: %d -> %d", prev.PerTxCap, next.PerTxCap))
	}
	if next.PeriodCap > prev.PeriodCap {
		out.WidenedBounds = append(out.WidenedBounds, fmt.Sprintf("period_cap: %d -> %d", prev.PeriodCap, next.PeriodCap))
	}
	if next.TotalBudget > prev.TotalBudget {
		out.WidenedBounds = append(out.WidenedBounds, fmt.Sprintf("total_budget: %d -> %d", prev.TotalBudget, next.TotalBudget))
	}
	if next.MaxFee > prev.MaxFee {
		out.WidenedBounds = append(out.WidenedBounds, fmt.Sprintf("max_fee: %d -> %d", prev.MaxFee, next.MaxFee))
	}
	if !prev.CanCreateChildren && next.CanCreateChildren {
		out.WidenedBounds = append(out.WidenedBounds, "can_create_children: false -> true")
	}
	slices.Sort(out.AddedDestinations)
	slices.Sort(out.RemovedDestinations)
	slices.Sort(out.WidenedBounds)
	return out
}

// ValidateCanonicalDestString checks whether s is a well-formed BRC-181 §3.2 `p2pkh:` or `script:` destination.
func ValidateCanonicalDestString(s string) error {
	if h, ok := strings.CutPrefix(s, "p2pkh:"); ok {
		if len(h) != 40 || h != strings.ToLower(h) {
			return fmt.Errorf("invalid p2pkh destination %q", s)
		}
		if _, err := hex.DecodeString(h); err != nil {
			return fmt.Errorf("invalid p2pkh hex %q", s)
		}
		return nil
	}
	if h, ok := strings.CutPrefix(s, "script:"); ok {
		if len(h) != 64 || h != strings.ToLower(h) {
			return fmt.Errorf("invalid script destination %q", s)
		}
		if _, err := hex.DecodeString(h); err != nil {
			return fmt.Errorf("invalid script hex %q", s)
		}
		return nil
	}
	return fmt.Errorf("canonical destination must start with p2pkh: or script:, got %q", s)
}

// NormalizeScriptBytes normalizes raw bytes, []int, hex string, or base64 string per BRC-181 §3.2.
func NormalizeScriptBytes(in any) ([]byte, error) {
	switch v := in.(type) {
	case []byte:
		if len(v) == 0 {
			return nil, fmt.Errorf("%w: empty locking script", ErrPolicyMalformed)
		}
		return append([]byte(nil), v...), nil
	case []int:
		if len(v) == 0 {
			return nil, fmt.Errorf("%w: empty locking script byte array", ErrPolicyMalformed)
		}
		out := make([]byte, len(v))
		for i, n := range v {
			if n < 0 || n > 255 {
				return nil, fmt.Errorf("%w: script byte[%d]=%d out of [0,255]", ErrPolicyMalformed, i, n)
			}
			out[i] = byte(n)
		}
		return out, nil
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil, fmt.Errorf("%w: empty locking script string", ErrPolicyMalformed)
		}
		if len(s)%2 == 0 {
			if b, err := hex.DecodeString(s); err == nil && len(b) > 0 {
				return b, nil
			}
		}
		if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) > 0 {
			return b, nil
		}
		return nil, fmt.Errorf("%w: locking script string is neither valid hex nor standard base64", ErrPolicyMalformed)
	default:
		return nil, fmt.Errorf("%w: unsupported locking script type %T", ErrPolicyMalformed, in)
	}
}

// CanonicalDestination implements BRC-181 §3.2 canonical destination computation:
//   - OP_RETURN (0x6a...) or OP_FALSE OP_RETURN (0x00 0x6a...) => ("", isData=true, nil)
//   - Exact 25-byte P2PKH (76 a9 14 <20> 88 ac) => ("p2pkh:<40hex>", false, nil)
//   - Any other script => ("script:<64hex single SHA256>", false, nil)
func CanonicalDestination(scriptInput any) (dest string, isData bool, err error) {
	b, err := NormalizeScriptBytes(scriptInput)
	if err != nil {
		return "", false, err
	}
	if b[0] == 0x6a || (len(b) >= 2 && b[0] == 0x00 && b[1] == 0x6a) {
		return "", true, nil
	}
	if len(b) == 25 && b[0] == 0x76 && b[1] == 0xa9 && b[2] == 0x14 && b[23] == 0x88 && b[24] == 0xac {
		return "p2pkh:" + hex.EncodeToString(b[3:23]), false, nil
	}
	sum := sha256.Sum256(b)
	return "script:" + hex.EncodeToString(sum[:]), false, nil
}
