package spendpolicy

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// CheckAndReserve executes the entire atomic BRC-181 §5 + §6 critical section under one lock:
//   - Rejects noSend, sendWith, acceptDelayedBroadcast, >1024 outputs, malformed amounts, non-zero OP_RETURN.
//   - Runs ordered checks 1..10 (first failure wins, exact normative reasons).
//   - Calls buildTx(reservedCoins) inside the lock so coin selection cannot double-select.
//   - Runs the normative 5-step post-build fee re-check (§5.3).
//   - Debits counters + persists durably to SQLite WAL, returning Reservation for out-of-lock sign+broadcast.
//
// Never panics or escapes errors from audit sinks (§5.5 / §5.7).
func (a *AgentAllowance) CheckAndReserve(
	req ActionRequest,
	buildTx func(reservedCoins map[string]bool) (*BuildTxResult, error),
) DecisionVerdict {
	var v DecisionVerdict
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				v = DecisionVerdict{
					Kind:   VerdictReject,
					Reason: fmt.Sprintf("malformed request: internal panic recovered (%v)", rec),
				}
			}
		}()
		v = a.checkAndReserveInternal(req, buildTx)
	}()
	seq := uint64(0)
	if v.Reservation != nil {
		seq = v.Reservation.Seq
	}
	a.emitAuditIsolated(AuditEvent{
		AccountID:   a.accountID,
		Origin:      req.Origin,
		Kind:        v.Kind,
		Reason:      v.Reason,
		TotalPayout: v.TotalPayout,
		FeeSats:     v.FeeSats,
		Seq:         seq,
		TimestampMS: a.nowMonoMS(),
	})
	return v
}

func (a *AgentAllowance) checkAndReserveInternal(
	req ActionRequest,
	buildTx func(reservedCoins map[string]bool) (*BuildTxResult, error),
) DecisionVerdict {
	// Fail-closed BRC-181 §7 option denials & §3.1 DoS output-count guard before acquiring lock.
	if req.NoSend {
		return DecisionVerdict{Kind: VerdictReject, Reason: "noSend on the autonomous path"}
	}
	if len(req.SendWith) > 0 {
		return DecisionVerdict{Kind: VerdictReject, Reason: "sendWith on the autonomous path"}
	}
	if req.AcceptDelayedBroadcast {
		return DecisionVerdict{Kind: VerdictReject, Reason: "delayed broadcast on the autonomous path"}
	}
	if len(req.Outputs) == 0 {
		return DecisionVerdict{Kind: VerdictReject, Reason: "malformed request: no outputs"}
	}
	if len(req.Outputs) > MaxOutputsPerAction {
		return DecisionVerdict{Kind: VerdictReject, Reason: fmt.Sprintf("malformed request: output count %d exceeds %d", len(req.Outputs), MaxOutputsPerAction)}
	}

	// §5.1 Request parsing + §3.2 canonical destination extraction & OP_RETURN 0-sat guard.
	var total int64
	dests := make([]string, 0, len(req.Outputs))
	for i, out := range req.Outputs {
		if out.Satoshis == nil {
			return DecisionVerdict{Kind: VerdictReject, Reason: fmt.Sprintf("malformed request: output %d missing satoshis", i)}
		}
		sats := *out.Satoshis
		if sats < 0 || sats > MaxSafeInt {
			return DecisionVerdict{Kind: VerdictReject, Reason: fmt.Sprintf("malformed request: output %d invalid satoshis %d", i, sats)}
		}
		if total > MaxSafeInt-sats {
			return DecisionVerdict{Kind: VerdictReject, Reason: "malformed request: output sum overflow"}
		}
		total += sats
		dest, isData, err := CanonicalDestination(out.LockingScript)
		if err != nil {
			return DecisionVerdict{Kind: VerdictReject, Reason: fmt.Sprintf("malformed request: output %d: %v", i, err)}
		}
		if isData {
			if sats != 0 {
				return DecisionVerdict{Kind: VerdictReject, Reason: "value on a data output", TotalPayout: total}
			}
			continue
		}
		dests = append(dests, dest)
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.state.ActiveEnvelope == nil {
		return DecisionVerdict{Kind: VerdictReject, Reason: "frozen: no active policy loaded", TotalPayout: total, CanonicalDests: dests}
	}
	pol := a.state.ActiveEnvelope.Payload
	nowMS := a.nowMonoMS()
	nowWallSec := a.nowWallSec()
	a.pruneLocked(nowMS)

	// Ordered 10-step check pipeline (§5.2, first failure wins, exact normative reason prefixes!).
	if fail := a.runPipelineChecksLocked(pol, req, total, dests, nowWallSec); fail != nil {
		return *fail
	}

	// §6: Call buildTx inside lock so concurrent threads cannot double-select coins!
	reservedMap := a.reservedCoinsMapLocked()
	var built *BuildTxResult
	if buildTx != nil {
		var bErr error
		built, bErr = buildTx(reservedMap)
		if bErr != nil {
			return DecisionVerdict{Kind: VerdictReject, Reason: fmt.Sprintf("build_tx failed: %v", bErr), TotalPayout: total, CanonicalDests: dests}
		}
	}
	if built == nil {
		built = &BuildTxResult{TracksFee: false}
	}
	for _, c := range built.ReservedCoins {
		if reservedMap[c] {
			return DecisionVerdict{Kind: VerdictReject, Reason: fmt.Sprintf("coin %s already reserved", c), TotalPayout: total, CanonicalDests: dests}
		}
	}

	// §5.3 Normative 5-step post-build fee re-check inside lock before any debit!
	var fee int64
	if built.TracksFee {
		if !built.FeeKnown {
			return DecisionVerdict{Kind: VerdictReject, Reason: "fee could not be determined", TotalPayout: total, CanonicalDests: dests}
		}
		if built.FeeSats < 0 {
			return DecisionVerdict{Kind: VerdictReject, Reason: "negative fee rejected", TotalPayout: total, FeeSats: built.FeeSats, CanonicalDests: dests}
		}
		if built.FeeSats > pol.MaxFee {
			return DecisionVerdict{Kind: VerdictReject, Reason: "fee cap exceeded", TotalPayout: total, FeeSats: built.FeeSats, CanonicalDests: dests}
		}
		fee = built.FeeSats
		periodSpent := a.periodSpentLocked()
		if periodSpent+total+fee > pol.PeriodCap {
			return DecisionVerdict{Kind: VerdictReject, Reason: "period cap exceeded", TotalPayout: total, FeeSats: fee, CanonicalDests: dests}
		}
		if a.state.SpentTotal+total+fee > pol.TotalBudget {
			return DecisionVerdict{Kind: VerdictReject, Reason: "total budget exhausted", TotalPayout: total, FeeSats: fee, CanonicalDests: dests}
		}
	}

	// §6 Atomic debit + reservation persistence under the lock!
	debit := total + fee
	seq := a.state.NextSeq
	a.state.NextSeq++
	a.state.SpentTotal += debit
	a.state.PeriodWindow = append(a.state.PeriodWindow, periodEntry{Seq: seq, TSMS: nowMS, Debit: debit})
	a.state.RateWindow = append(a.state.RateWindow, rateEntry{Seq: seq, TSMS: nowMS})
	a.state.BurstWindow = append(a.state.BurstWindow, burstEntry{Seq: seq, TSMS: nowMS})
	for _, d := range dests {
		a.state.SeenDests = append(a.state.SeenDests, seenDestEntry{Seq: seq, TSMS: nowMS, Dest: d})
	}
	coinsCopy := append([]string(nil), built.ReservedCoins...)
	a.state.HeldReservations[seq] = HeldReservation{
		Seq:           seq,
		Debit:         debit,
		ReservedCoins: coinsCopy,
		CreatedAtMS:   nowMS,
	}
	if err := a.persistLocked(); err != nil {
		// Undo in-memory mutation if SQLite durability fails (fail-closed §6).
		a.undoCountersBySeqLocked(seq, debit)
		delete(a.state.HeldReservations, seq)
		return DecisionVerdict{Kind: VerdictReject, Reason: fmt.Sprintf("persist allowance failed: %v", err), TotalPayout: total, FeeSats: fee, CanonicalDests: dests}
	}

	return DecisionVerdict{
		Kind:   VerdictAllowAuto,
		Reason: "within policy",
		Reservation: &Reservation{
			allowance:     a,
			Seq:           seq,
			Debit:         debit,
			TotalPayout:   total,
			FeeSats:       fee,
			TxHandle:      built.TxHandle,
			ReservedCoins: coinsCopy,
		},
		TotalPayout:    total,
		FeeSats:        fee,
		CanonicalDests: dests,
	}
}

func (a *AgentAllowance) runPipelineChecksLocked(
	pol PolicyRecord,
	req ActionRequest,
	total int64,
	dests []string,
	nowWallSec int64,
) *DecisionVerdict {
	reject := func(reason string) *DecisionVerdict {
		return &DecisionVerdict{Kind: VerdictReject, Reason: reason, TotalPayout: total, CanonicalDests: dests}
	}

	// Check 1: Kill switch (frozen), FIRST.
	if a.state.Frozen {
		return reject("frozen: " + a.state.FreezeReason)
	}
	// Check 2: Expiry.
	if pol.ExpiryEpoch != 0 && nowWallSec >= pol.ExpiryEpoch {
		return reject("policy expired")
	}
	// Check 3: Origin binding.
	if req.Origin == "" || req.Origin == "local-unspecified" || req.Origin != pol.OriginToken {
		return reject("origin not bound to this agent policy")
	}
	// Check 4: Per-tx cap (supporting §5.8 tighten-only caller per-request cap & Check-1 re-entry waiver).
	effPerTx := pol.PerTxCap
	tightenedByCaller := false
	if req.PerRequestMaxCap != nil && *req.PerRequestMaxCap >= 0 && *req.PerRequestMaxCap < effPerTx {
		effPerTx = *req.PerRequestMaxCap
		tightenedByCaller = true
	}
	overPerTxWaived := req.Waivers != nil && req.Waivers.AllowOverPerTx && !tightenedByCaller
	overPerTxEscalate := false
	if total > effPerTx && !overPerTxWaived {
		if pol.EscalateOverPerTx && a.hasAttended && !tightenedByCaller {
			overPerTxEscalate = true
		} else {
			reason := "over per-tx cap"
			if tightenedByCaller {
				reason = fmt.Sprintf("over per-tx cap: caller ceiling %d (signed cap %d)", effPerTx, pol.PerTxCap)
			}
			return &DecisionVerdict{Kind: VerdictReject, Reason: reason, EffectiveCap: effPerTx, SignedCap: pol.PerTxCap, TotalPayout: total, CanonicalDests: dests}
		}
	}
	// Check 5: Destination allowlist (evaluated jointly with Check 4 escalation so one attended click
	// reviews both triggers and a non-escalatable Check 5 rejects immediately without wasting operator review).
	allowSet := make(map[string]bool, len(pol.DestAllowlist))
	for _, d := range pol.DestAllowlist {
		allowSet[d] = true
	}
	capMap := make(map[string]int64, len(pol.DestCaps))
	for _, dc := range pol.DestCaps {
		capMap[dc.Dest] = dc.Cap
	}
	var off []string
	for _, d := range dests {
		if !allowSet[d] {
			if _, ok := capMap[d]; !ok {
				off = append(off, d)
			}
		}
	}
	offAllowlistWaived := req.Waivers != nil && req.Waivers.AllowOffAllowlist
	if len(off) > 0 && !offAllowlistWaived {
		if pol.EscalateOffAllowlist && a.hasAttended {
			if overPerTxEscalate {
				return &DecisionVerdict{
					Kind:              VerdictEscalate,
					Reason:            "over per-tx cap and off-allowlist destination(s)",
					EscalationKind:    EscalateBoth,
					OffAllowlistDests: off,
					EffectiveCap:      effPerTx,
					SignedCap:         pol.PerTxCap,
					TotalPayout:       total,
					CanonicalDests:    dests,
				}
			}
			return &DecisionVerdict{
				Kind:              VerdictEscalate,
				Reason:            "off-allowlist destination(s)",
				EscalationKind:    EscalateOffAllowlist,
				OffAllowlistDests: off,
				TotalPayout:       total,
				CanonicalDests:    dests,
			}
		}
		return reject("off-allowlist destination(s): " + strings.Join(off, ", "))
	}
	if overPerTxEscalate {
		return &DecisionVerdict{
			Kind:           VerdictEscalate,
			Reason:         "over per-tx cap",
			EscalationKind: EscalateOverPerTx,
			EffectiveCap:   effPerTx,
			SignedCap:      pol.PerTxCap,
			TotalPayout:    total,
			CanonicalDests: dests,
		}
	}
	// Check 6: Per-destination cap (tighten-only).
	var minDestCap int64
	hasDestCap := false
	for _, d := range dests {
		if c, ok := capMap[d]; ok {
			if !hasDestCap || c < minDestCap {
				minDestCap = c
				hasDestCap = true
			}
		}
	}
	if hasDestCap && total > minDestCap {
		return &DecisionVerdict{Kind: VerdictReject, Reason: "over per-destination cap", EffectiveCap: minDestCap, SignedCap: pol.PerTxCap, TotalPayout: total, CanonicalDests: dests}
	}
	// Check 7: Rolling period cap.
	if a.periodSpentLocked()+total > pol.PeriodCap {
		return reject("over period cap")
	}
	// Check 8: Rate limit.
	if int64(len(a.state.RateWindow)) >= pol.RateLimit {
		return reject("rate limit exceeded")
	}
	// Check 9: Total budget (hard stop).
	if a.state.SpentTotal+total > pol.TotalBudget {
		return reject("total budget exhausted")
	}
	// Check 10: Circuit breakers (latches durable freeze until attended operator unfreeze!).
	if pol.CBBurstPerS != 0 && int64(len(a.state.BurstWindow))+1 > pol.CBBurstPerS {
		a.state.Frozen = true
		a.state.FreezeReason = "circuit breaker: burst"
		_ = a.persistLocked()
		return reject("circuit breaker: burst")
	}
	if pol.CBMaxNewDests != 0 {
		seenSet := make(map[string]bool)
		for _, sd := range a.state.SeenDests {
			// BRC-181 §3.1: destinations curated into dest_allowlist or dest_caps MUST NOT be counted as novel!
			if !allowSet[sd.Dest] {
				if _, ok := capMap[sd.Dest]; !ok {
					seenSet[sd.Dest] = true
				}
			}
		}
		newDistinct := 0
		for _, d := range dests {
			if allowSet[d] {
				continue
			}
			if _, ok := capMap[d]; ok {
				continue
			}
			if !seenSet[d] {
				seenSet[d] = true
				newDistinct++
			}
		}
		if int64(len(seenSet)) > pol.CBMaxNewDests && newDistinct > 0 {
			a.state.Frozen = true
			a.state.FreezeReason = "circuit breaker: too many new destinations"
			_ = a.persistLocked()
			return reject("circuit breaker: too many new destinations")
		}
	}
	return nil
}

func (a *AgentAllowance) periodSpentLocked() int64 {
	var sum int64
	for _, e := range a.state.PeriodWindow {
		sum += e.Debit
	}
	return sum
}

func (a *AgentAllowance) pruneLocked(nowMS int64) {
	if a.state.ActiveEnvelope == nil {
		return
	}
	pol := a.state.ActiveEnvelope.Payload
	periodCut := nowMS - pol.PeriodWindowS*1000
	rateCut := nowMS - pol.RateWindowS*1000
	burstCut := nowMS - 1000

	a.state.PeriodWindow = slices.DeleteFunc(a.state.PeriodWindow, func(e periodEntry) bool {
		return e.TSMS < periodCut
	})
	a.state.RateWindow = slices.DeleteFunc(a.state.RateWindow, func(e rateEntry) bool {
		return e.TSMS < rateCut
	})
	a.state.BurstWindow = slices.DeleteFunc(a.state.BurstWindow, func(e burstEntry) bool {
		return e.TSMS < burstCut
	})
	a.state.SeenDests = slices.DeleteFunc(a.state.SeenDests, func(e seenDestEntry) bool {
		return e.TSMS < periodCut
	})
}

func (a *AgentAllowance) commitReservation(seq uint64, txid string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if hr, ok := a.state.HeldReservations[seq]; ok {
		hr.Settled = true
		hr.TxID = txid
		a.state.HeldReservations[seq] = hr
		return a.persistLocked()
	}
	return nil
}

func (a *AgentAllowance) markReservationUncertain(seq uint64, meta UncertainTxMeta) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if hr, ok := a.state.HeldReservations[seq]; ok {
		hr.Settled = true
		hr.Uncertain = true
		if txid := strings.TrimSpace(meta.TxID); txid != "" {
			hr.TxID = txid
		}
		if dest := strings.TrimSpace(meta.DestAddress); dest != "" {
			hr.DestAddress = dest
		}
		if meta.ChangeSats > 0 {
			hr.ChangeVout = meta.ChangeVout
			hr.ChangeSats = meta.ChangeSats
		}
		if beef := strings.TrimSpace(meta.SignedBeefHex); beef != "" {
			hr.SignedBeefHex = beef
		}
		a.state.HeldReservations[seq] = hr
		return a.persistLocked()
	}
	return nil
}

func (a *AgentAllowance) rollbackReservation(seq uint64, _ string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	hr, ok := a.state.HeldReservations[seq]
	if !ok {
		return nil
	}
	a.undoCountersBySeqLocked(seq, hr.Debit)
	delete(a.state.HeldReservations, seq)
	return a.persistLocked()
}

// undoCountersBySeqLocked implements BRC-181 §6 identity-based rollback across EVERY window
// (spent_total, period, rate, burst, and seen-destinations), never pop-last.
func (a *AgentAllowance) undoCountersBySeqLocked(seq uint64, debit int64) {
	a.state.SpentTotal -= debit
	if a.state.SpentTotal < 0 {
		a.state.SpentTotal = 0
	}
	a.state.PeriodWindow = slices.DeleteFunc(a.state.PeriodWindow, func(e periodEntry) bool { return e.Seq == seq })
	a.state.RateWindow = slices.DeleteFunc(a.state.RateWindow, func(e rateEntry) bool { return e.Seq == seq })
	a.state.BurstWindow = slices.DeleteFunc(a.state.BurstWindow, func(e burstEntry) bool { return e.Seq == seq })
	a.state.SeenDests = slices.DeleteFunc(a.state.SeenDests, func(e seenDestEntry) bool { return e.Seq == seq })
}

func (a *AgentAllowance) persistLocked() error {
	raw, err := json.Marshal(&a.state)
	if err != nil {
		return err
	}
	return a.store.SaveBRC181AllowanceState(a.accountID, a.state.OriginToken, raw)
}

func (a *AgentAllowance) nowMonoMS() int64 {
	if a.monoNowFn != nil {
		return a.monoNowFn()
	}
	return a.wallBaseMS + time.Since(a.monoBase).Milliseconds()
}

func (a *AgentAllowance) nowWallSec() int64 {
	if a.wallNowFn != nil {
		return a.wallNowFn()
	}
	return time.Now().Unix()
}

func (a *AgentAllowance) emitAuditIsolated(ev AuditEvent) {
	if a.auditSink == nil {
		return
	}
	defer func() {
		if rec := recover(); rec != nil {
			// BRC-181 §5.7 / §7: fail-loud to stderr, NEVER mutate fund state or abort spend!
			fmt.Fprintf(os.Stderr, "brc181 audit sink panic (isolated): %v\n", rec)
		}
	}()
	a.auditSink(ev)
}
