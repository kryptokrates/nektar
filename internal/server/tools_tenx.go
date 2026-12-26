package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/store"
)

// DecideApprovalInput resolves a pending policy approval or toggles the SpendGuard KILL switch.
type DecideApprovalInput struct {
	ApprovalID    string `json:"approvalId,omitempty"`
	Approve       bool   `json:"approve"`
	SetKillSwitch *bool  `json:"setKillSwitch,omitempty"`
}

// errToolForbidden marks authorization / profile denials so HTTP tool handlers return 403 Forbidden.
var errToolForbidden = errors.New("forbidden")

func (tb *Toolbox) requireOperatorCallerAuth(ctx context.Context) error {
	if auth, ok := CallerAuthFromContext(ctx); ok && auth.IsOperator {
		return nil
	}
	return fmt.Errorf("%w: operator authentication required", errToolForbidden)
}

// ExecWalletStatus returns a read-only wallet + SpendGuard + pending operator approval count snapshot.
func (tb *Toolbox) ExecWalletStatus(ctx context.Context) map[string]any {
	prof := tb.BuildNetworkProfile(ctx)
	if tb.mem != nil && tb.mem.Chain() != nil {
		mergeMaps(prof, tb.BuildWalletSnapshot(ctx, false))
	}
	pendingCount := 0
	if tb.mem != nil {
		pendingCount = tb.mem.PendingBRC181EscalationCount()
	}
	prof["pendingApprovalsCount"] = pendingCount
	prof["killSwitch"] = killSwitchActive(tb.mem)
	return prof
}

// ExecListApprovals lists pending operator escalations (Secret Door / iLang referrals) and SpendGuard limits.
func (tb *Toolbox) ExecListApprovals(_ context.Context) (map[string]any, error) {
	var pending []store.BRC181EscalationRecord
	if tb.mem != nil {
		if list, err := tb.mem.ListBRC181Escalations("pending", "", 50); err == nil {
			pending = list
		}
	}
	if pending == nil {
		pending = []store.BRC181EscalationRecord{}
	}
	var maxDeal, maxDay uint64
	if tb.mem != nil && tb.mem.Chain() != nil && tb.mem.Chain().SpendGuard() != nil {
		_, maxDay, maxDeal, _ = tb.mem.Chain().SpendGuard().Stats()
	}
	return map[string]any{
		"approvals":      pending,
		"killSwitch":     killSwitchActive(tb.mem),
		"maxPerDealSats": maxDeal,
		"maxPerDaySats":  maxDay,
	}, nil
}

// ExecDecideApproval approves/denies a pending operator escalation or toggles the SpendGuard KILL switch,
// strictly requiring verified operator authentication.
func (tb *Toolbox) ExecDecideApproval(ctx context.Context, in DecideApprovalInput) (map[string]any, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	if in.SetKillSwitch != nil {
		if tb.mem == nil || tb.mem.Chain() == nil || tb.mem.Chain().SpendGuard() == nil {
			return nil, errors.New("spend guard unavailable")
		}
		setKillSwitchState(tb.mem, *in.SetKillSwitch)
		if tb.sessionAudit != nil {
			_, _ = tb.sessionAudit.AppendEvent("spendpolicy_kill_switch", map[string]any{"killed": *in.SetKillSwitch})
		}
		return map[string]any{"ok": true, "killSwitch": *in.SetKillSwitch}, nil
	}
	id := strings.TrimSpace(in.ApprovalID)
	if id == "" {
		return nil, errors.New("approvalId is required")
	}
	if tb.mem == nil {
		return nil, errors.New("escalation store unavailable")
	}
	res, err := tb.mem.DecideBRC181Escalation(ctx, id, in.Approve, "")
	if err != nil {
		return nil, err
	}
	if tb.sessionAudit != nil {
		_, _ = tb.sessionAudit.AppendEvent("operator_approval_decided", map[string]any{
			"approvalId": id,
			"approved":   in.Approve,
			"status":     res.Status,
		})
	}
	return map[string]any{"ok": true, "approvalId": id, "approved": in.Approve, "status": res.Status}, nil
}
