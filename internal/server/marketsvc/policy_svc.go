package marketsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/marketpolicy"
	"github.com/kryptokrates/nektar-core/store"
)

const kvMarketPolicyV1 = "nektar_market_policy_v1"

// ErrPolicyEscalationRequired indicates an autonomous AI agent hit a soft BRC-181 spend cap and was queued for 1-click human approval.
var ErrPolicyEscalationRequired = errors.New("marketpolicy: agent action queued for 1-click human approval")

// GetPolicyEnvelope returns the active signed BRC-179 + BRC-181 Market Policy (initializing PresetGuardrail on first boot).
func (e *Engine) GetPolicyEnvelope(ctx context.Context) (*marketpolicy.SignedMarketPolicyEnvelope, error) {
	e.cacheMu.Lock()
	if e.cachedPolicy != nil {
		cp := *e.cachedPolicy
		e.cacheMu.Unlock()
		return &cp, nil
	}
	e.cacheMu.Unlock()

	selfPub, selfHandle, netName := e.selfIdentity()
	e.mu.Lock()
	var env marketpolicy.SignedMarketPolicyEnvelope
	found := false
	if e.mem != nil && e.mem.DB() != nil {
		found, _ = e.mem.DB().GetJSON(kvMarketPolicyV1, &env)
	}
	e.mu.Unlock()

	if found && env.Schema == marketpolicy.SchemaVersion {
		if err := marketpolicy.VerifySignedEnvelope(&env); err == nil {
			env.Policy.Normalize()
			e.cacheMu.Lock()
			cp := env
			e.cachedPolicy = &cp
			e.cacheMu.Unlock()
			return &env, nil
		}
	}
	def := marketpolicy.NewPresetPolicy(marketpolicy.PresetGuardrail, netName)
	def.IssuerPubHex = selfPub
	def.IssuerHandle = selfHandle
	if hubs := e.activeHubs(nil); len(hubs) > 0 {
		def.Publish.DefaultHubs = hubs
		def.Spend.DestAllowlist = hubs
	}
	built, err := e.signPolicyEnvelope(ctx, def)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.mem != nil && e.mem.DB() != nil {
		_ = e.mem.DB().SetJSON(kvMarketPolicyV1, built)
	}
	e.mu.Unlock()
	e.cacheMu.Lock()
	cp := *built
	e.cachedPolicy = &cp
	e.cacheMu.Unlock()
	return built, nil
}

func (e *Engine) signPolicyEnvelope(ctx context.Context, pol marketpolicy.MarketPolicy) (*marketpolicy.SignedMarketPolicyEnvelope, error) {
	selfPub, selfHandle, netName := e.selfIdentity()
	pol.Network = netName
	if selfHandle != "" {
		pol.IssuerHandle = selfHandle
	}
	if pol.UpdatedAt == 0 {
		pol.UpdatedAt = time.Now().Unix()
	}
	var signPub string
	var signFn func([]byte) ([]byte, error)
	if e.mem != nil && e.mem.Chain() != nil {
		if sp, err := e.mem.Chain().SigningPubKeyHex(ctx); err == nil && sp != "" {
			signPub = sp
			signFn = func(digest []byte) ([]byte, error) {
				return e.mem.Chain().SignDigest(ctx, digest)
			}
		}
	}
	if signPub == "" {
		signPub = selfPub
	}
	return marketpolicy.BuildSignedEnvelope(pol, signPub, signFn)
}

// SavePolicy normalizes, cryptographically signs, and persists an updated BRC-179 + BRC-181 MarketPolicy.
func (e *Engine) SavePolicy(ctx context.Context, pol marketpolicy.MarketPolicy) (*marketpolicy.SignedMarketPolicyEnvelope, error) {
	pol.UpdatedAt = time.Now().Unix()
	pol.Normalize()
	env, err := e.signPolicyEnvelope(ctx, pol)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.mem != nil && e.mem.DB() != nil {
		if err := e.mem.DB().SetJSON(kvMarketPolicyV1, env); err != nil {
			e.mu.Unlock()
			return nil, err
		}
	}
	e.mu.Unlock()
	e.cacheMu.Lock()
	cp := *env
	e.cachedPolicy = &cp
	e.cacheMu.Unlock()
	e.emitEvent("policy_updated", map[string]any{
		"preset":      env.Policy.Preset,
		"digest":      env.PolicyDigestHex,
		"humanFp":     env.HumanManifestFingerprint,
		"agentFp":     env.AgentManifestFingerprint,
		"vaultMode":   env.Policy.Publish.VaultSaleMode,
		"perTxCap":    env.Policy.Spend.PerTxCapSats,
		"periodCap":   env.Policy.Spend.PeriodCapSats,
	})
	return env, nil
}

// ApplyPreset loads one of the 4 curated BRC-179 + BRC-181 presets and signs & saves it as the active policy.
func (e *Engine) ApplyPreset(ctx context.Context, presetID string) (*marketpolicy.SignedMarketPolicyEnvelope, error) {
	_, _, netName := e.selfIdentity()
	cur, _ := e.GetPolicyEnvelope(ctx)
	pol := marketpolicy.NewPresetPolicy(presetID, netName)
	if hubs := e.activeHubs(nil); len(hubs) > 0 && len(pol.Publish.DefaultHubs) == 0 {
		pol.Publish.DefaultHubs = hubs
	}
	if cur != nil && len(cur.Policy.SpaceOverrides) > 0 {
		pol.SpaceOverrides = cur.Policy.SpaceOverrides
	}
	return e.SavePolicy(ctx, pol)
}

// ExportPolicyJSON serializes the signed portable `.policy.json` envelope for backup or team sharing.
func (e *Engine) ExportPolicyJSON(ctx context.Context) ([]byte, *marketpolicy.SignedMarketPolicyEnvelope, error) {
	env, err := e.GetPolicyEnvelope(ctx)
	if err != nil {
		return nil, nil, err
	}
	raw, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return raw, env, nil
}

// ImportPolicyJSON verifies an incoming `.policy.json` envelope fail-closed, re-signs with this node's identity, and activates it.
func (e *Engine) ImportPolicyJSON(ctx context.Context, raw []byte) (*marketpolicy.SignedMarketPolicyEnvelope, error) {
	parsed, err := marketpolicy.ParseAndVerifyEnvelope(raw)
	if err != nil {
		return nil, err
	}
	return e.SavePolicy(ctx, parsed.Policy)
}

func (e *Engine) computeRuntimeCounters(pol marketpolicy.MarketPolicy, counterpartyHandle, counterpartyPub string) marketpolicy.RuntimeCounters {
	e.mu.Lock()
	st := e.loadStateLocked()
	e.mu.Unlock()

	now := time.Now().Unix()
	window := pol.Spend.PeriodWindowSec
	if window <= 0 {
		window = 86400
	}
	periodFloor := now - window
	minFloor := now - 60

	var c marketpolicy.RuntimeCounters
	seenEver := make(map[string]bool)
	seenBeforePeriod := make(map[string]bool)
	seenNewInPeriod := make(map[string]bool)

	// Walk oldest-first to accurately classify new counterparties within the active period window.
	for i := len(st.History) - 1; i >= 0; i-- {
		h := st.History[i]
		if h.Status == "reclaimed" || h.Direction != "out" {
			continue
		}
		sats := h.GrossSats
		if sats == 0 {
			sats = h.NetSats
		}
		c.SpentLifetimeSats += sats
		peerKey := strings.ToLower(strings.TrimSpace(firstNonEmpty(h.CounterpartyPubHex, h.CounterpartyHandle)))
		if h.AtUnix < periodFloor {
			if peerKey != "" {
				seenBeforePeriod[peerKey] = true
				seenEver[peerKey] = true
			}
			continue
		}
		c.SpentInPeriodSats += sats
		if h.AtUnix >= minFloor && sats > 0 {
			c.ActionsLastMin++
		}
		if peerKey != "" {
			seenEver[peerKey] = true
			if !seenBeforePeriod[peerKey] {
				seenNewInPeriod[peerKey] = true
			}
		}
	}
	c.NewCounterpartiesInPeriod = len(seenNewInPeriod)
	candKey := strings.ToLower(strings.TrimSpace(firstNonEmpty(counterpartyPub, counterpartyHandle)))
	if candKey != "" && !seenEver[candKey] {
		c.IsNewCounterparty = true
	}
	if e.mem != nil && e.mem.Chain() != nil && e.mem.Chain().SpendGuard() != nil {
		sgSpentToday, _, _, _ := e.mem.Chain().SpendGuard().Stats()
		if sgSpentToday > c.SpentInPeriodSats {
			c.SpentInPeriodSats = sgSpentToday
		}
	}
	return c
}

// EvaluateAction runs the `<1 ms` deterministic BRC-179 + BRC-181 policy check as Step 0 without side effects.
func (e *Engine) EvaluateAction(ctx context.Context, req marketpolicy.ActionRequest) marketpolicy.EvalOutcome {
	env, err := e.GetPolicyEnvelope(ctx)
	var pol marketpolicy.MarketPolicy
	if err == nil && env != nil {
		pol = env.Policy
	} else {
		_, _, netName := e.selfIdentity()
		pol = marketpolicy.NewPresetPolicy(marketpolicy.PresetGuardrail, netName)
	}
	if req.PriceSats > 0 && e.mem != nil && e.mem.Chain() != nil && e.mem.Chain().SpendGuard() != nil {
		sg := e.mem.Chain().SpendGuard()
		if sg.KillSwitchActive() {
			return marketpolicy.EvalOutcome{
				Verdict:        marketpolicy.VerdictDeny,
				BRC179Decision: marketpolicy.DecisionDenyOperator,
				Code:           "SPENDGUARD_KILLSWITCH",
				Reason:         "Outbound wallet broadcasts are paused (kill switch active)",
			}
		}
		sgSpent, sgMaxDay, _, _ := sg.Stats()
		if sgMaxDay > 0 && (pol.Spend.PeriodCapSats == 0 || sgMaxDay < pol.Spend.PeriodCapSats) {
			pol.Spend.PeriodCapSats = sgMaxDay
			_ = sgSpent
		}
	}
	counters := e.computeRuntimeCounters(pol, req.CounterpartyHandle, req.CounterpartyPubHex)
	return marketpolicy.Evaluate(pol, req, counters)
}

func (e *Engine) enforcePolicyFirst(ctx context.Context, req marketpolicy.ActionRequest, reason string) (marketpolicy.EvalOutcome, error) {
	out := e.EvaluateAction(ctx, req)
	if out.Verdict == marketpolicy.VerdictAllow {
		return out, nil
	}
	isAgent := strings.EqualFold(strings.TrimSpace(req.Actor), "agent")
	if out.Verdict == marketpolicy.VerdictEscalate && isAgent {
		if e.mem != nil && e.mem.DB() != nil {
			now := time.Now().Unix()
			sum := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%d|%d", req.Action, reason, req.PriceSats, now))
			sumHex := hex.EncodeToString(sum[:])
			_ = e.mem.DB().CreateBRC181Escalation(store.BRC181EscalationRecord{
				ID:               "mkt-esc-" + sumHex[:12],
				Kind:             "ilang_judge",
				Status:           "pending",
				OriginToken:      "mcp-agent",
				Shard:            firstNonEmpty(req.Space, "market"),
				EscalationKind:   strings.ToLower(out.Code),
				EscalationReason: fmt.Sprintf("Market %s (%d sats): %s", reason, req.PriceSats, out.Reason),
				AmountSats:       int64(min(req.PriceSats, 1<<62)), // #nosec G115 -- clamped
				DestSummary:      reason,
				PolicyDigestHex:  sumHex,
				RequestSHA256:    sumHex,
				CreatedAt:        now,
				ExpiresAt:        now + 3600,
			})
		}
		return out, fmt.Errorf("%w: [%s] %s", ErrPolicyEscalationRequired, out.Code, out.Reason)
	}
	return out, fmt.Errorf("market policy blocked [%s]: %s", out.Code, out.Reason)
}
