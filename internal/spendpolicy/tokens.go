package spendpolicy

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// AgentTokenPrefix is the normative BRC-181 §4 bearer-token prefix.
const AgentTokenPrefix = "agt_"

// TokenBinding maps one opt-in BRC-181 §4 session bearer token to its bound `(AgentID, AccountID, Allowance)`.
type TokenBinding struct {
	AgentID   string
	AccountID int64
	Allowance *AgentAllowance
}

type tokenEntry struct {
	token   []byte
	binding TokenBinding
}

// TokenRegistry implements BRC-181 §4 and §10 constant-time bearer-token resolution across the
// ENTIRE registered token set (preventing partition timing probes) with instant Revoke/RevokeAll.
//
// In Nektar, zero-directory BRC-104 holder-of-key auth (`origin_token = agentPubHex`) is the default;
// TokenRegistry is strictly opt-in for external BRC-5/BRC-100 `X-Agent-Token` clients.
type TokenRegistry struct {
	mu      sync.RWMutex
	entries []tokenEntry
}

// NewTokenRegistry constructs an empty session-scoped constant-time bearer-token registry.
func NewTokenRegistry() *TokenRegistry {
	return &TokenRegistry{}
}

// Mint generates a fresh CSPRNG `agt_<base64url(32B)>` token bound to `allowance`, enforcing
// `agentID == allowance.Policy.OriginToken` at mint time (BRC-181 §4 defense in depth).
func (r *TokenRegistry) Mint(agentID string, allowance *AgentAllowance) (string, error) {
	if allowance == nil || allowance.state.ActiveEnvelope == nil {
		return "", errors.New("brc181: allowance with active policy is required to mint agent token")
	}
	id := strings.TrimSpace(agentID)
	if id == "" || id == "local-unspecified" {
		return "", errors.New("brc181: invalid agentID for bearer token mint")
	}
	snap := allowance.Snapshot(0)
	if id != snap.OriginToken {
		return "", fmt.Errorf("brc181: binding agentID %q != allowance origin_token %q", id, snap.OriginToken)
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("brc181: generate token entropy: %w", err)
	}
	tok := AgentTokenPrefix + base64.RawURLEncoding.EncodeToString(raw[:])
	r.mu.Lock()
	r.entries = append(r.entries, tokenEntry{
		token: []byte(tok),
		binding: TokenBinding{
			AgentID:   id,
			AccountID: snap.AccountID,
			Allowance: allowance,
		},
	})
	r.mu.Unlock()
	return tok, nil
}

// Resolve performs a constant-time scan across EVERY entry in the registry (never short-circuiting)
// per BRC-181 §10 so timing cannot leak valid token values or registry ordering.
func (r *TokenRegistry) Resolve(candidate string) (TokenBinding, bool) {
	if r == nil || !strings.HasPrefix(candidate, AgentTokenPrefix) {
		return TokenBinding{}, false
	}
	candBytes := []byte(candidate)
	r.mu.RLock()
	defer r.mu.RUnlock()
	matchedIdx := -1
	for i, ent := range r.entries {
		if subtle.ConstantTimeCompare(candBytes, ent.token) == 1 {
			matchedIdx = i
		}
	}
	if matchedIdx < 0 {
		return TokenBinding{}, false
	}
	return r.entries[matchedIdx].binding, true
}

// Revoke instantly removes one bearer token from the registry (BRC-181 §9).
func (r *TokenRegistry) Revoke(token string) bool {
	if r == nil || token == "" {
		return false
	}
	candBytes := []byte(token)
	r.mu.Lock()
	defer r.mu.Unlock()
	matchedIdx := -1
	for i, ent := range r.entries {
		if subtle.ConstantTimeCompare(candBytes, ent.token) == 1 {
			matchedIdx = i
		}
	}
	if matchedIdx < 0 {
		return false
	}
	clear(r.entries[matchedIdx].token)
	r.entries = append(r.entries[:matchedIdx], r.entries[matchedIdx+1:]...)
	return true
}

// RevokeAll instantly clears every active session bearer token (global kill switch, BRC-181 §9).
func (r *TokenRegistry) RevokeAll() {
	if r == nil {
		return
	}
	r.mu.Lock()
	for i := range r.entries {
		clear(r.entries[i].token)
	}
	r.entries = nil
	r.mu.Unlock()
}
