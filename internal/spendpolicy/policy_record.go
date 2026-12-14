// Package spendpolicy implements BRC-181 (Wallet-Enforced Autonomous-Agent Spend Policy,
// type "brc-181/agent-policy/1").
//
// It is a Layer-1 pure-Go package with zero net/http or private-key custody dependencies.
// Private-key signing is delegated strictly to internal/wallet via callback.
package spendpolicy

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar/internal/core"
)

const (
	// PolicyType is the normative BRC-181 §3.1 domain separator carried inside the signed payload.
	PolicyType = "brc-181/agent-policy/1"
	// SignatureAlg is the normative BRC-181 §3.4 signature algorithm identifier.
	SignatureAlg = "ECDSA-SHA256-secp256k1"
	// MaxSafeInt is the normative BRC-181 §3.3 upper bound (2^53 - 1) for JSON number interop.
	MaxSafeInt int64 = (1 << 53) - 1
	// MaxAllowlistEntries caps dest_allowlist and dest_caps length per BRC-181 §3.1.
	MaxAllowlistEntries = 1024
	// MaxOutputsPerAction caps outputs per createAction before parsing per BRC-181 §3.1.
	MaxOutputsPerAction = 1024
	// MaxCanonicalBytes caps canonical policy payload size per BRC-181 §3.1 (256 KiB).
	MaxCanonicalBytes = 256 * 1024
)

// Sentinel errors for BRC-181 envelope validation, supersession, delegation, and fail-closed broadcast.
var (
	ErrPolicyMalformed    = errors.New("brc181: malformed policy payload")
	ErrPolicyUntrusted    = errors.New("brc181: policy issuer does not match pinned issuer key")
	ErrPolicyInvalidSig   = errors.New("brc181: invalid ECDSA-SHA256-secp256k1 signature")
	ErrPolicySuperseded   = errors.New("brc181: policy (issued_at, nonce) is not strictly newer than loaded policy")
	ErrPolicyReused       = errors.New("brc181: policy envelope already authorized another ledger")
	ErrAccountMismatch    = errors.New("brc181: policy account_id does not match target ledger account")
	ErrDelegationDenied   = errors.New("brc181: child delegation violates parent policy bounds")
	ErrBroadcastUncertain = errors.New("ERR_BROADCAST_UNCERTAIN: broadcast outcome uncertain; debit and reservation held fail-closed pending chain reconciliation")
)

// DestCapEntry represents one [canonical_dest, tighter_per_tx_cap] pair in BRC-181 §3.1 `dest_caps`.
type DestCapEntry struct {
	Dest string
	Cap  int64
}

// MarshalJSON encodes DestCapEntry as the normative 2-element JSON tuple `[canonical_dest, cap]`.
func (d DestCapEntry) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('[')
	capmanifest.WriteCanonicalJSONString(&buf, d.Dest)
	buf.WriteByte(',')
	buf.WriteString(strconv.FormatInt(d.Cap, 10))
	buf.WriteByte(']')
	return buf.Bytes(), nil
}

// UnmarshalJSON strictly decodes a 2-element tuple `[string, int>=1]`.
func (d *DestCapEntry) UnmarshalJSON(raw []byte) error {
	var elems []json.RawMessage
	if err := json.Unmarshal(raw, &elems); err != nil || len(elems) != 2 {
		return fmt.Errorf("%w: dest_caps entry must be a 2-element array [dest, cap]", ErrPolicyMalformed)
	}
	var dest string
	if err := json.Unmarshal(elems[0], &dest); err != nil {
		return fmt.Errorf("%w: dest_caps[0] must be a string", ErrPolicyMalformed)
	}
	capVal, err := parseStrictJSONInt64(elems[1])
	if err != nil || capVal < 1 {
		return fmt.Errorf("%w: dest_caps[1] must be an integer >= 1", ErrPolicyMalformed)
	}
	d.Dest = dest
	d.Cap = capVal
	return nil
}

// PolicyRecord is the exact 24-field signed BRC-181 §3.1 autonomous-agent spend policy payload.
type PolicyRecord struct {
	Type                 string         `json:"type"`
	OriginToken          string         `json:"origin_token"`
	AccountID            int64          `json:"account_id"`
	Issuer               string         `json:"issuer"`
	IssuedAt             int64          `json:"issued_at"`
	Nonce                string         `json:"nonce"`
	PerTxCap             int64          `json:"per_tx_cap"`
	PeriodCap            int64          `json:"period_cap"`
	MaxFee               int64          `json:"max_fee"`
	PeriodWindowS        int64          `json:"period_window_s"`
	TotalBudget          int64          `json:"total_budget"`
	DestAllowlist        []string       `json:"dest_allowlist"`
	RateLimit            int64          `json:"rate_limit"`
	RateWindowS          int64          `json:"rate_window_s"`
	ExpiryEpoch          int64          `json:"expiry_epoch"`
	Purpose              string         `json:"purpose"`
	CBBurstPerS          int64          `json:"cb_burst_per_s"`
	CBMaxNewDests        int64          `json:"cb_max_new_dests"`
	EscalateOverPerTx    bool           `json:"escalate_over_per_tx"`
	EscalateOffAllowlist bool           `json:"escalate_off_allowlist"`
	DestCaps             []DestCapEntry `json:"dest_caps"`
	CanCreateChildren    bool           `json:"can_create_children"`
	DelegationDepth      int64          `json:"delegation_depth"`
	ChildBudgetCeiling   int64          `json:"child_budget_ceiling"`
}

// PolicySignature carries the BRC-181 §3.4 signature metadata over SHA256(canonicalPayload).
type PolicySignature struct {
	Alg       string `json:"alg"`
	Issuer    string `json:"issuer"`
	Signature string `json:"signature"`
}

// SignedPolicyEnvelope is the normative BRC-181 §3.4 interoperable wire envelope.
type SignedPolicyEnvelope struct {
	Payload   PolicyRecord    `json:"payload"`
	Sig       PolicySignature `json:"sig"`
	Canonical string          `json:"canonical,omitempty"`
}

var requiredPolicyFields = map[string]struct{}{
	"account_id": {}, "can_create_children": {}, "cb_burst_per_s": {}, "cb_max_new_dests": {},
	"child_budget_ceiling": {}, "delegation_depth": {}, "dest_allowlist": {}, "dest_caps": {},
	"escalate_off_allowlist": {}, "escalate_over_per_tx": {}, "expiry_epoch": {}, "issued_at": {},
	"issuer": {}, "max_fee": {}, "nonce": {}, "origin_token": {},
	"per_tx_cap": {}, "period_cap": {}, "period_window_s": {}, "purpose": {},
	"rate_limit": {}, "rate_window_s": {}, "total_budget": {}, "type": {},
}

// ParsePolicyRecordStrict parses a BRC-181 §3.1 JSON payload enforcing exact 24-field presence,
// zero unknown keys, strict non-boolean integer decoding, and all normative range invariants.
func ParsePolicyRecordStrict(raw []byte) (PolicyRecord, error) {
	if len(raw) > MaxCanonicalBytes*2 {
		return PolicyRecord{}, fmt.Errorf("%w: payload exceeds maximum wire size", ErrPolicyMalformed)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: invalid JSON object: %w", ErrPolicyMalformed, err)
	}
	if len(fields) != len(requiredPolicyFields) {
		return PolicyRecord{}, fmt.Errorf("%w: expected exactly %d fields, got %d", ErrPolicyMalformed, len(requiredPolicyFields), len(fields))
	}
	for k := range requiredPolicyFields {
		if _, ok := fields[k]; !ok {
			return PolicyRecord{}, fmt.Errorf("%w: missing required field %q", ErrPolicyMalformed, k)
		}
	}
	for k := range fields {
		if _, ok := requiredPolicyFields[k]; !ok {
			return PolicyRecord{}, fmt.Errorf("%w: unrecognized field %q", ErrPolicyMalformed, k)
		}
	}

	var p PolicyRecord
	var err error
	if p.Type, err = parseStrictJSONString(fields["type"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: type: %w", ErrPolicyMalformed, err)
	}
	if p.OriginToken, err = parseStrictJSONString(fields["origin_token"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: origin_token: %w", ErrPolicyMalformed, err)
	}
	if p.AccountID, err = parseStrictJSONInt64(fields["account_id"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: account_id: %w", ErrPolicyMalformed, err)
	}
	if p.Issuer, err = parseStrictJSONString(fields["issuer"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: issuer: %w", ErrPolicyMalformed, err)
	}
	if p.IssuedAt, err = parseStrictJSONInt64(fields["issued_at"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: issued_at: %w", ErrPolicyMalformed, err)
	}
	if p.Nonce, err = parseStrictJSONString(fields["nonce"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: nonce: %w", ErrPolicyMalformed, err)
	}
	if p.PerTxCap, err = parseStrictJSONInt64(fields["per_tx_cap"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: per_tx_cap: %w", ErrPolicyMalformed, err)
	}
	if p.PeriodCap, err = parseStrictJSONInt64(fields["period_cap"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: period_cap: %w", ErrPolicyMalformed, err)
	}
	if p.MaxFee, err = parseStrictJSONInt64(fields["max_fee"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: max_fee: %w", ErrPolicyMalformed, err)
	}
	if p.PeriodWindowS, err = parseStrictJSONInt64(fields["period_window_s"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: period_window_s: %w", ErrPolicyMalformed, err)
	}
	if p.TotalBudget, err = parseStrictJSONInt64(fields["total_budget"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: total_budget: %w", ErrPolicyMalformed, err)
	}
	if p.RateLimit, err = parseStrictJSONInt64(fields["rate_limit"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: rate_limit: %w", ErrPolicyMalformed, err)
	}
	if p.RateWindowS, err = parseStrictJSONInt64(fields["rate_window_s"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: rate_window_s: %w", ErrPolicyMalformed, err)
	}
	if p.ExpiryEpoch, err = parseStrictJSONInt64(fields["expiry_epoch"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: expiry_epoch: %w", ErrPolicyMalformed, err)
	}
	if p.Purpose, err = parseStrictJSONString(fields["purpose"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: purpose: %w", ErrPolicyMalformed, err)
	}
	if p.CBBurstPerS, err = parseStrictJSONInt64(fields["cb_burst_per_s"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: cb_burst_per_s: %w", ErrPolicyMalformed, err)
	}
	if p.CBMaxNewDests, err = parseStrictJSONInt64(fields["cb_max_new_dests"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: cb_max_new_dests: %w", ErrPolicyMalformed, err)
	}
	if p.EscalateOverPerTx, err = parseStrictJSONBool(fields["escalate_over_per_tx"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: escalate_over_per_tx: %w", ErrPolicyMalformed, err)
	}
	if p.EscalateOffAllowlist, err = parseStrictJSONBool(fields["escalate_off_allowlist"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: escalate_off_allowlist: %w", ErrPolicyMalformed, err)
	}
	if p.CanCreateChildren, err = parseStrictJSONBool(fields["can_create_children"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: can_create_children: %w", ErrPolicyMalformed, err)
	}
	if p.DelegationDepth, err = parseStrictJSONInt64(fields["delegation_depth"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: delegation_depth: %w", ErrPolicyMalformed, err)
	}
	if p.ChildBudgetCeiling, err = parseStrictJSONInt64(fields["child_budget_ceiling"]); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: child_budget_ceiling: %w", ErrPolicyMalformed, err)
	}
	var allowRaw []json.RawMessage
	if err := json.Unmarshal(fields["dest_allowlist"], &allowRaw); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: dest_allowlist must be an array", ErrPolicyMalformed)
	}
	p.DestAllowlist = make([]string, len(allowRaw))
	for i, item := range allowRaw {
		s, sErr := parseStrictJSONString(item)
		if sErr != nil {
			return PolicyRecord{}, fmt.Errorf("%w: dest_allowlist[%d]: %w", ErrPolicyMalformed, i, sErr)
		}
		p.DestAllowlist[i] = s
	}
	var capsRaw []json.RawMessage
	if err := json.Unmarshal(fields["dest_caps"], &capsRaw); err != nil {
		return PolicyRecord{}, fmt.Errorf("%w: dest_caps must be an array", ErrPolicyMalformed)
	}
	p.DestCaps = make([]DestCapEntry, len(capsRaw))
	for i, item := range capsRaw {
		var entry DestCapEntry
		if err := json.Unmarshal(item, &entry); err != nil {
			return PolicyRecord{}, fmt.Errorf("%w: dest_caps[%d]: %w", ErrPolicyMalformed, i, err)
		}
		p.DestCaps[i] = entry
	}
	if err := p.Validate(); err != nil {
		return PolicyRecord{}, err
	}
	return p, nil
}

// Validate enforces all BRC-181 §3.1 structural, range, allowlist, and delegation invariants.
func (p PolicyRecord) Validate() error {
	if p.Type != PolicyType {
		return fmt.Errorf("%w: unsupported type %q (require %q)", ErrPolicyMalformed, p.Type, PolicyType)
	}
	if p.OriginToken == "" || p.OriginToken == "local-unspecified" {
		return fmt.Errorf("%w: invalid origin_token %q", ErrPolicyMalformed, p.OriginToken)
	}
	if len(p.Issuer) != 66 || p.Issuer != strings.ToLower(p.Issuer) {
		return fmt.Errorf("%w: issuer must be 66 lowercase hex chars", ErrPolicyMalformed)
	}
	if _, _, err := core.ParseStrictCompressedPubKey(p.Issuer); err != nil {
		return fmt.Errorf("%w: invalid issuer compressed pubkey: %w", ErrPolicyMalformed, err)
	}
	if len(p.Nonce) < 16 || len(p.Nonce)%2 != 0 || p.Nonce != strings.ToLower(p.Nonce) {
		return fmt.Errorf("%w: nonce must be >= 8 bytes lowercase hex", ErrPolicyMalformed)
	}
	if _, err := hex.DecodeString(p.Nonce); err != nil {
		return fmt.Errorf("%w: nonce must be valid hex", ErrPolicyMalformed)
	}
	for _, nf := range []struct {
		name string
		val  int64
		minV int64
	}{
		{"account_id", p.AccountID, 0},
		{"issued_at", p.IssuedAt, 0},
		{"per_tx_cap", p.PerTxCap, 0},
		{"period_cap", p.PeriodCap, 0},
		{"max_fee", p.MaxFee, 0},
		{"period_window_s", p.PeriodWindowS, 1},
		{"total_budget", p.TotalBudget, 0},
		{"rate_limit", p.RateLimit, 0},
		{"rate_window_s", p.RateWindowS, 1},
		{"expiry_epoch", p.ExpiryEpoch, 0},
		{"cb_burst_per_s", p.CBBurstPerS, 0},
		{"cb_max_new_dests", p.CBMaxNewDests, 0},
		{"delegation_depth", p.DelegationDepth, 0},
		{"child_budget_ceiling", p.ChildBudgetCeiling, 0},
	} {
		if nf.val < nf.minV || nf.val > MaxSafeInt {
			return fmt.Errorf("%w: %s=%d out of valid range [%d, %d]", ErrPolicyMalformed, nf.name, nf.val, nf.minV, MaxSafeInt)
		}
	}
	if !p.CanCreateChildren && p.ChildBudgetCeiling != 0 {
		return fmt.Errorf("%w: child_budget_ceiling must be 0 when can_create_children is false", ErrPolicyMalformed)
	}
	if len(p.DestAllowlist) > MaxAllowlistEntries {
		return fmt.Errorf("%w: dest_allowlist length %d exceeds %d", ErrPolicyMalformed, len(p.DestAllowlist), MaxAllowlistEntries)
	}
	if len(p.DestCaps) > MaxAllowlistEntries {
		return fmt.Errorf("%w: dest_caps length %d exceeds %d", ErrPolicyMalformed, len(p.DestCaps), MaxAllowlistEntries)
	}
	for i, d := range p.DestAllowlist {
		if err := ValidateCanonicalDestString(d); err != nil {
			return fmt.Errorf("%w: dest_allowlist[%d]: %w", ErrPolicyMalformed, i, err)
		}
		if i > 0 && p.DestAllowlist[i-1] >= d {
			return fmt.Errorf("%w: dest_allowlist must be strictly sorted ascending and deduplicated", ErrPolicyMalformed)
		}
	}
	for i, dc := range p.DestCaps {
		if err := ValidateCanonicalDestString(dc.Dest); err != nil {
			return fmt.Errorf("%w: dest_caps[%d]: %w", ErrPolicyMalformed, i, err)
		}
		if dc.Cap < 1 || dc.Cap > MaxSafeInt {
			return fmt.Errorf("%w: dest_caps[%d] cap=%d out of range", ErrPolicyMalformed, i, dc.Cap)
		}
		if i > 0 && p.DestCaps[i-1].Dest >= dc.Dest {
			return fmt.Errorf("%w: dest_caps must be strictly sorted ascending by destination with unique entries", ErrPolicyMalformed)
		}
	}
	canon, err := p.CanonicalPayloadBytes()
	if err != nil {
		return err
	}
	if len(canon) > MaxCanonicalBytes {
		return fmt.Errorf("%w: canonical payload size %d exceeds 256 KiB cap", ErrPolicyMalformed, len(canon))
	}
	return nil
}

// NormalizeForSigning sorts and deduplicates dest_allowlist and dest_caps and sets PolicyType.
func (p *PolicyRecord) NormalizeForSigning() {
	if p.Type == "" {
		p.Type = PolicyType
	}
	p.Issuer = strings.ToLower(strings.TrimSpace(p.Issuer))
	p.Nonce = strings.ToLower(strings.TrimSpace(p.Nonce))
	if p.DestAllowlist == nil {
		p.DestAllowlist = []string{}
	}
	slices.Sort(p.DestAllowlist)
	p.DestAllowlist = slices.Compact(p.DestAllowlist)
	if p.DestCaps == nil {
		p.DestCaps = []DestCapEntry{}
	}
	slices.SortFunc(p.DestCaps, func(a, b DestCapEntry) int {
		return strings.Compare(a.Dest, b.Dest)
	})
}

// CanonicalPayloadBytes serializes the 24-field PolicyRecord into the exact BRC-181 §3.3
// sorted-key, tight-separator, ASCII-escaped JSON byte string `C`.
func (p PolicyRecord) CanonicalPayloadBytes() ([]byte, error) {
	var buf bytes.Buffer
	writeInt := func(k string, v int64, comma bool) {
		if comma {
			buf.WriteByte(',')
		}
		buf.WriteByte('"')
		buf.WriteString(k)
		buf.WriteString(`":`)
		buf.WriteString(strconv.FormatInt(v, 10))
	}
	writeBool := func(k string, v bool, comma bool) {
		if comma {
			buf.WriteByte(',')
		}
		buf.WriteByte('"')
		buf.WriteString(k)
		buf.WriteString(`":`)
		if v {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	}
	writeStr := func(k, v string, comma bool) {
		if comma {
			buf.WriteByte(',')
		}
		buf.WriteByte('"')
		buf.WriteString(k)
		buf.WriteString(`":`)
		capmanifest.WriteCanonicalJSONString(&buf, v)
	}

	// Keys strictly sorted ascending by Unicode code point (BRC-181 §3.3):
	buf.WriteByte('{')
	writeInt("account_id", p.AccountID, false)
	writeBool("can_create_children", p.CanCreateChildren, true)
	writeInt("cb_burst_per_s", p.CBBurstPerS, true)
	writeInt("cb_max_new_dests", p.CBMaxNewDests, true)
	writeInt("child_budget_ceiling", p.ChildBudgetCeiling, true)
	writeInt("delegation_depth", p.DelegationDepth, true)

	buf.WriteString(`,"dest_allowlist":[`)
	for i, d := range p.DestAllowlist {
		if i > 0 {
			buf.WriteByte(',')
		}
		capmanifest.WriteCanonicalJSONString(&buf, d)
	}
	buf.WriteByte(']')

	buf.WriteString(`,"dest_caps":[`)
	for i, dc := range p.DestCaps {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteByte('[')
		capmanifest.WriteCanonicalJSONString(&buf, dc.Dest)
		buf.WriteByte(',')
		buf.WriteString(strconv.FormatInt(dc.Cap, 10))
		buf.WriteByte(']')
	}
	buf.WriteByte(']')

	writeBool("escalate_off_allowlist", p.EscalateOffAllowlist, true)
	writeBool("escalate_over_per_tx", p.EscalateOverPerTx, true)
	writeInt("expiry_epoch", p.ExpiryEpoch, true)
	writeInt("issued_at", p.IssuedAt, true)
	writeStr("issuer", p.Issuer, true)
	writeInt("max_fee", p.MaxFee, true)
	writeStr("nonce", p.Nonce, true)
	writeStr("origin_token", p.OriginToken, true)
	writeInt("per_tx_cap", p.PerTxCap, true)
	writeInt("period_cap", p.PeriodCap, true)
	writeInt("period_window_s", p.PeriodWindowS, true)
	writeStr("purpose", p.Purpose, true)
	writeInt("rate_limit", p.RateLimit, true)
	writeInt("rate_window_s", p.RateWindowS, true)
	writeInt("total_budget", p.TotalBudget, true)
	writeStr("type", p.Type, true)
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// PayloadDigest computes the single SHA-256 digest `SHA256(C)` per BRC-181 §3.3.
func (p PolicyRecord) PayloadDigest() ([32]byte, string, error) {
	c, err := p.CanonicalPayloadBytes()
	if err != nil {
		return [32]byte{}, "", err
	}
	sum := sha256.Sum256(c)
	return sum, hex.EncodeToString(sum[:]), nil
}

// SignPolicyPayload validates, canonicalizes, hashes (single SHA-256), and signs a PolicyRecord
// using caller-supplied `signDigest` (delegated strictly to internal/wallet).
func SignPolicyPayload(p PolicyRecord, signDigest func(digest32 []byte) ([]byte, error)) (*SignedPolicyEnvelope, error) {
	p.NormalizeForSigning()
	if err := p.Validate(); err != nil {
		return nil, err
	}
	canon, err := p.CanonicalPayloadBytes()
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(canon)
	sigDER, err := signDigest(sum[:])
	if err != nil {
		return nil, fmt.Errorf("brc181: sign policy payload: %w", err)
	}
	return &SignedPolicyEnvelope{
		Payload: p,
		Sig: PolicySignature{
			Alg:       SignatureAlg,
			Issuer:    p.Issuer,
			Signature: hex.EncodeToString(sigDER),
		},
		Canonical: string(canon),
	}, nil
}

// ParseSignedEnvelopeJSON parses a raw BRC-181 §3.4 wire envelope JSON while strictly checking
// all 24 payload fields and optional `canonical` literal string equality.
func ParseSignedEnvelopeJSON(raw []byte) (*SignedPolicyEnvelope, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("%w: invalid envelope JSON: %w", ErrPolicyMalformed, err)
	}
	payloadRaw, ok := top["payload"]
	if !ok {
		return nil, fmt.Errorf("%w: envelope missing payload", ErrPolicyMalformed)
	}
	sigRaw, ok := top["sig"]
	if !ok {
		return nil, fmt.Errorf("%w: envelope missing sig", ErrPolicyMalformed)
	}
	p, err := ParsePolicyRecordStrict(payloadRaw)
	if err != nil {
		return nil, err
	}
	var sig PolicySignature
	if err := json.Unmarshal(sigRaw, &sig); err != nil {
		return nil, fmt.Errorf("%w: invalid sig object: %w", ErrPolicyMalformed, err)
	}
	canonicalStr := ""
	if cRaw, has := top["canonical"]; has && !bytes.Equal(bytes.TrimSpace(cRaw), []byte("null")) {
		s, sErr := parseStrictJSONString(cRaw)
		if sErr != nil {
			return nil, fmt.Errorf("%w: canonical must be a literal JSON string: %w", ErrPolicyMalformed, sErr)
		}
		canonicalStr = s
	}
	return &SignedPolicyEnvelope{
		Payload:   p,
		Sig:       sig,
		Canonical: canonicalStr,
	}, nil
}

// VerifyPolicyEnvelope executes all four normative BRC-181 §3.4 verification steps:
//  1. Structural validation & canonical byte reproduction (including optional `canonical` match).
//  2. Issuer binding (`sig.issuer == payload.issuer == pinnedIssuerPubHex`).
//  3. Strict ASN.1 DER ECDSA signature verification over single `SHA256(C)`.
//  4. Returns the verified canonical payload digest hex.
func VerifyPolicyEnvelope(env *SignedPolicyEnvelope, pinnedIssuerPubHex string) (string, error) {
	if env == nil {
		return "", fmt.Errorf("%w: nil envelope", ErrPolicyMalformed)
	}
	if err := env.Payload.Validate(); err != nil {
		return "", err
	}
	canon, err := env.Payload.CanonicalPayloadBytes()
	if err != nil {
		return "", err
	}
	if env.Canonical != "" && env.Canonical != string(canon) {
		return "", fmt.Errorf("%w: envelope canonical string mismatches recomputed canonical bytes", ErrPolicyMalformed)
	}
	if env.Sig.Alg != SignatureAlg {
		return "", fmt.Errorf("%w: unsupported sig.alg %q (require %q)", ErrPolicyMalformed, env.Sig.Alg, SignatureAlg)
	}
	if env.Sig.Issuer != env.Payload.Issuer {
		return "", fmt.Errorf("%w: sig.issuer %q != payload.issuer %q", ErrPolicyUntrusted, env.Sig.Issuer, env.Payload.Issuer)
	}
	pin := strings.ToLower(strings.TrimSpace(pinnedIssuerPubHex))
	if pin == "" {
		return "", fmt.Errorf("%w: pinned issuer key is required", ErrPolicyUntrusted)
	}
	if env.Payload.Issuer != pin {
		return "", fmt.Errorf("%w: policy issuer %s != pinned issuer %s", ErrPolicyUntrusted, env.Payload.Issuer, pin)
	}
	pub, _, err := core.ParseStrictCompressedPubKey(env.Payload.Issuer)
	if err != nil {
		return "", fmt.Errorf("%w: invalid issuer pubkey: %w", ErrPolicyUntrusted, err)
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(env.Sig.Signature))
	if err != nil {
		return "", fmt.Errorf("%w: invalid signature hex", ErrPolicyInvalidSig)
	}
	sig, err := parseStrictDERForBRC181(sigBytes)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrPolicyInvalidSig, err)
	}
	sum := sha256.Sum256(canon)
	if !sig.Verify(sum[:], pub) {
		return "", fmt.Errorf("%w: ECDSA verification failed", ErrPolicyInvalidSig)
	}
	return hex.EncodeToString(sum[:]), nil
}

// Supersedes reports whether `candidate` is strictly greater than `current` under BRC-181 §9's
// total order `(issued_at, nonce)` (integer issued_at first, then byte-wise lowercase hex nonce).
func Supersedes(candidate, current PolicyRecord) bool {
	if candidate.IssuedAt != current.IssuedAt {
		return candidate.IssuedAt > current.IssuedAt
	}
	return candidate.Nonce > current.Nonce
}

// ValidateChildPolicy enforces BRC-181 §3.5 signed delegation attenuation invariants.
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
	if child.PerTxCap > parent.PerTxCap {
		return fmt.Errorf("%w: child per_tx_cap %d exceeds parent per_tx_cap %d", ErrDelegationDenied, child.PerTxCap, parent.PerTxCap)
	}
	if child.MaxFee > parent.MaxFee {
		return fmt.Errorf("%w: child max_fee %d exceeds parent max_fee %d", ErrDelegationDenied, child.MaxFee, parent.MaxFee)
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

// parseStrictDERForBRC181 strictly parses ASN.1 DER (r, s) per BRC-181 §3.4:
// SEQUENCE tag 0x30, exact outer length covering remaining bytes, two INTEGER (0x02) tags with
// positive minimal big-endian encodings (no negative MSB, no unnecessary leading 0x00), zero trailing bytes.
func parseStrictDERForBRC181(b []byte) (*ec.Signature, error) {
	if len(b) < 8 || len(b) > 73 || b[0] != 0x30 {
		return nil, errors.New("invalid DER sequence header")
	}
	outerLen := int(b[1])
	if outerLen&0x80 != 0 || outerLen+2 != len(b) {
		return nil, errors.New("non-canonical DER outer length or trailing bytes")
	}
	pos := 2
	parseInt := func() (*big.Int, error) {
		if pos+2 > len(b) || b[pos] != 0x02 {
			return nil, errors.New("missing DER INTEGER tag")
		}
		n := int(b[pos+1])
		pos += 2
		if n <= 0 || pos+n > len(b) {
			return nil, errors.New("invalid DER INTEGER length")
		}
		valBytes := b[pos : pos+n]
		pos += n
		if valBytes[0]&0x80 != 0 {
			return nil, errors.New("negative DER INTEGER")
		}
		if n > 1 && valBytes[0] == 0x00 && valBytes[1]&0x80 == 0 {
			return nil, errors.New("unnecessary leading zero in DER INTEGER")
		}
		v := new(big.Int).SetBytes(valBytes)
		if v.Sign() <= 0 || v.Cmp(ec.S256().N) >= 0 {
			return nil, errors.New("DER scalar out of secp256k1 order range")
		}
		return v, nil
	}
	r, err := parseInt()
	if err != nil {
		return nil, err
	}
	s, err := parseInt()
	if err != nil {
		return nil, err
	}
	if pos != len(b) {
		return nil, errors.New("trailing bytes after DER second integer")
	}
	return &ec.Signature{R: r, S: s}, nil
}

func parseStrictJSONString(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '"' {
		return "", errors.New("expected JSON string")
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", err
	}
	return s, nil
}

func parseStrictJSONBool(raw json.RawMessage) (bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, nil
	}
	return false, errors.New("expected JSON boolean")
}

// parseStrictJSONInt64 rejects booleans, strings, floats, exponents, leading '+' or leading zeros (§3.3/§5.5).
func parseStrictJSONInt64(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, errors.New("empty integer")
	}
	for i, c := range trimmed {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("non-digit byte %q in integer", c)
		}
		if i == 0 && len(trimmed) > 1 && c == '0' {
			return 0, errors.New("leading zero in JSON integer")
		}
	}
	v, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil {
		return 0, err
	}
	if v < 0 || v > MaxSafeInt {
		return 0, fmt.Errorf("integer %d outside [0, %d]", v, MaxSafeInt)
	}
	return v, nil
}
