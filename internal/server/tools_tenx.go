package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/store"
)

// DecideApprovalInput resolves a pending market policy approval or toggles the SpendGuard KILL switch.
type DecideApprovalInput struct {
	ApprovalID    string `json:"approvalId,omitempty"`
	Approve       bool   `json:"approve"`
	SetKillSwitch *bool  `json:"setKillSwitch,omitempty"`
	UICapToken    string `json:"uiCapToken,omitempty"`
}

// MintUIApprovalCapabilityToken derives a per-process HMAC capability token embedded exclusively
// into the `ui://nektar/wallet-switchboard` SEP-1865 resource (never returned in LLM tool JSON)
// so prompt-injected models cannot self-approve their own blocked out-of-policy deals.
func (tb *Toolbox) MintUIApprovalCapabilityToken() string {
	salt := core.ProcessHMACSalt()
	mac := hmac.New(sha256.New, salt[:])
	_, _ = mac.Write([]byte("nektar-ui-wallet-approval-v1:"))
	if tb != nil && tb.mem != nil && tb.mem.Chain() != nil {
		_, _ = mac.Write([]byte(tb.mem.Chain().Network()))
		_, _ = mac.Write([]byte(":"))
		_, _ = mac.Write([]byte(tb.mem.Chain().IdentityPubHex()))
	}
	return hex.EncodeToString(mac.Sum(nil)[:20])
}

// errToolForbidden marks authorization / capability-token / profile denials so HTTP tool handlers return 403 Forbidden.
var errToolForbidden = errors.New("forbidden")

func (tb *Toolbox) verifyUIApprovalAuth(_ context.Context, uiCapToken string) error {
	want := tb.MintUIApprovalCapabilityToken()
	got := strings.TrimSpace(uiCapToken)
	if len(got) > 0 && len(got) == len(want) && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
		return nil
	}
	return fmt.Errorf("%w: spend approval requires verified ui://nektar/wallet-switchboard capability token", errToolForbidden)
}

func (tb *Toolbox) verifyUIOrOperatorAuth(ctx context.Context, uiCapToken string) error {
	if auth, ok := CallerAuthFromContext(ctx); ok && auth.IsOperator {
		return nil
	}
	return tb.verifyUIApprovalAuth(ctx, uiCapToken)
}

// ExecSearchMarket performs a zero-spend read-only ranked search across active Hubs for Capsules.
func (tb *Toolbox) ExecSearchMarket(ctx context.Context, in market.SearchMarketInput) (*market.SearchMarketResult, error) {
	if tb.broker != nil {
		return tb.broker.SearchAndRankMarket(ctx, in)
	}
	return &market.SearchMarketResult{
		Query:                   in.Query,
		UntrustedMetadataNotice: market.UntrustedMarketMetadataNotice,
	}, nil
}

// ExecWalletStatus returns a read-only agent-profile wallet + fuel pool + SpendPolicy + pending approval count snapshot.
func (tb *Toolbox) ExecWalletStatus(ctx context.Context) map[string]any {
	prof := tb.BuildNetworkProfile(ctx)
	pendingCount := 0
	if tb.mem != nil && tb.mem.DB() != nil {
		if list, err := tb.mem.DB().ListPendingApprovals(); err == nil {
			pendingCount = len(list)
		}
	}
	killSwitch := false
	if tb.mkt != nil {
		killSwitch = tb.mkt.Policy().KillSwitch
	}
	prof["pendingApprovalsCount"] = pendingCount
	prof["killSwitch"] = killSwitch
	return prof
}

// ExecListApprovals lists pending SpendPolicy ApprovalRecords for `ui://nektar/wallet-switchboard`.
func (tb *Toolbox) ExecListApprovals(_ context.Context) (map[string]any, error) {
	var pending []store.ApprovalRecord
	if tb.mem != nil && tb.mem.DB() != nil {
		if list, err := tb.mem.DB().ListPendingApprovals(); err == nil {
			pending = list
		}
	}
	if pending == nil {
		pending = []store.ApprovalRecord{}
	}
	killSwitch := false
	var maxDeal, maxDay uint64
	if tb.mkt != nil {
		p := tb.mkt.Policy()
		killSwitch = p.KillSwitch
		maxDeal = p.MaxSatsPerDeal
		maxDay = p.MaxSatsPerDay
	}
	return map[string]any{
		"approvals":      pending,
		"killSwitch":     killSwitch,
		"maxPerDealSats": maxDeal,
		"maxPerDaySats":  maxDay,
	}, nil
}

// ExecDecideApproval approves/denies a pending SpendPolicy approval or toggles the KILL switch,
// strictly requiring operator auth OR the UI-only capability token embedded in `ui://nektar/wallet-switchboard`.
func (tb *Toolbox) ExecDecideApproval(ctx context.Context, in DecideApprovalInput) (map[string]any, error) {
	if err := tb.verifyUIApprovalAuth(ctx, in.UICapToken); err != nil {
		return nil, err
	}
	if in.SetKillSwitch != nil {
		if tb.mkt == nil {
			return nil, errors.New("spend policy unavailable")
		}
		tb.mkt.Policy().SetKillSwitch(*in.SetKillSwitch)
		if tb.sessionAudit != nil {
			_, _ = tb.sessionAudit.AppendEvent("spendpolicy_kill_switch", map[string]any{"killed": *in.SetKillSwitch})
		}
		return map[string]any{"ok": true, "killSwitch": *in.SetKillSwitch}, nil
	}
	id := strings.TrimSpace(in.ApprovalID)
	if id == "" {
		return nil, errors.New("approvalId is required")
	}
	if tb.broker != nil {
		if _, _, err := tb.broker.ApproveAndExecute(ctx, id, in.Approve); err != nil {
			return nil, err
		}
	} else if tb.mem != nil && tb.mem.DB() != nil {
		if _, err := tb.mem.DB().DecideApproval(id, in.Approve); err != nil {
			return nil, err
		}
	} else {
		return nil, errors.New("approval store unavailable")
	}
	if tb.sessionAudit != nil {
		_, _ = tb.sessionAudit.AppendEvent("spendpolicy_approval_decided", map[string]any{
			"approvalId": id,
			"approved":   in.Approve,
		})
	}
	return map[string]any{"ok": true, "approvalId": id, "approved": in.Approve}, nil
}
