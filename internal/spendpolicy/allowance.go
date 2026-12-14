package spendpolicy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// VerdictKind is the three-valued BRC-181 §5 enforcement outcome.
type VerdictKind string

const (
	VerdictAllowAuto VerdictKind = "ALLOW_AUTO"
	VerdictEscalate  VerdictKind = "ESCALATE"
	VerdictReject    VerdictKind = "REJECT"
)

// ActionOutput describes one output of an untrusted agent spend request (BRC-181 §5.1).
type ActionOutput struct {
	Satoshis      *int64 // pointer so missing satoshis is distinguished from 0 (§5.5)
	LockingScript any    // []byte | []int | hex string | base64 string
}

// EscalationKind classifies which BRC-181 §5.2 escalatable bound(s) triggered an ESCALATE referral.
type EscalationKind string

const (
	EscalateOverPerTx    EscalationKind = "over_per_tx"
	EscalateOffAllowlist EscalationKind = "off_allowlist"
	EscalateBoth         EscalationKind = "over_per_tx_and_off_allowlist"
)

// EscalationWaivers carries strictly operator-verified, single-use waivers when re-entering
// CheckAndReserve at Check 1 after an attended human approval (BRC-181 §5.2).
// NEVER populate from untrusted agent input. Checks 1-3, 6-10, §5.3 fee re-check, and ledger
// debits ALWAYS remain enforced.
type EscalationWaivers struct {
	ApprovalID        string
	AllowOverPerTx    bool
	AllowOffAllowlist bool
}

// ActionRequest represents one untrusted autonomous spend request evaluated by AgentAllowance.
type ActionRequest struct {
	Origin                 string
	Outputs                []ActionOutput
	NoSend                 bool
	SendWith               []string
	AcceptDelayedBroadcast bool
	PerRequestMaxCap       *int64             // optional §5.8 caller tighten-only ceiling
	Waivers                *EscalationWaivers // strictly internal operator-approved Check-1 re-entry waivers
}

// BuildTxResult is returned by the caller's atomic coin-selection/tx-building callback inside the
// Section 6 critical section.
type BuildTxResult struct {
	TxHandle       any
	ReservedCoins  []string
	TracksFee      bool   // true if builder tracks fees; false => builder reports no fee (§5.3)
	FeeKnown       bool   // when TracksFee=true and FeeKnown=false => UNKNOWN fee -> REJECT (§5.3)
	FeeSats        int64  // may be negative only to test §5.3 check 2 rejection
}

// DecisionVerdict is the structured outcome of CheckAndReserve (every error becomes a REJECT verdict, §5.5).
type DecisionVerdict struct {
	Kind              VerdictKind    `json:"kind"`
	Reason            string         `json:"reason"`
	EscalationKind    EscalationKind `json:"escalationKind,omitempty"`
	OffAllowlistDests []string       `json:"offAllowlistDests,omitempty"`
	EffectiveCap      int64          `json:"effectiveCap,omitempty"`
	SignedCap         int64          `json:"signedCap,omitempty"`
	Reservation       *Reservation   `json:"-"`
	TotalPayout       int64          `json:"totalPayout"`
	FeeSats           int64          `json:"feeSats"`
	CanonicalDests    []string       `json:"canonicalDests,omitempty"`
}

// AuditEvent is emitted to an optional isolated audit sink on every decision path (§5.7).
type AuditEvent struct {
	AccountID   int64       `json:"accountId"`
	Origin      string      `json:"origin"`
	Kind        VerdictKind `json:"kind"`
	Reason      string      `json:"reason"`
	TotalPayout int64       `json:"totalPayout"`
	FeeSats     int64       `json:"feeSats"`
	Seq         uint64      `json:"seq,omitempty"`
	TimestampMS int64       `json:"timestampMs"`
}

// PersistenceStore is the durable persistence backend required by BRC-181 §6 & §9 (satisfied by *store.DB).
type PersistenceStore interface {
	LoadBRC181AllowanceState(accountID int64, originToken string) ([]byte, bool, error)
	SaveBRC181AllowanceState(accountID int64, originToken string, stateJSON []byte) error
	ClaimBRC181Envelope(digestHex string, accountID int64, originToken string, issuedAt int64, nonce string) (alreadyClaimed bool, err error)
	HasBRC181Envelope(digestHex string) (bool, error)
}

type periodEntry struct {
	Seq   uint64 `json:"seq"`
	TSMS  int64  `json:"tsMs"`
	Debit int64  `json:"debit"`
}

type rateEntry struct {
	Seq  uint64 `json:"seq"`
	TSMS int64  `json:"tsMs"`
}

type burstEntry struct {
	Seq  uint64 `json:"seq"`
	TSMS int64  `json:"tsMs"`
}

type seenDestEntry struct {
	Seq  uint64 `json:"seq"`
	TSMS int64  `json:"tsMs"`
	Dest string `json:"dest"`
}

// HeldReservation records one active or uncertain coin reservation persisted for crash/reconcile visibility (§5.6).
type HeldReservation struct {
	Seq           uint64   `json:"seq"`
	Debit         int64    `json:"debit"`
	ReservedCoins []string `json:"reservedCoins,omitempty"`
	CreatedAtMS   int64    `json:"createdAtMs"`
	Settled       bool     `json:"settled"`
	Uncertain     bool     `json:"uncertain,omitempty"`
	TxID          string   `json:"txid,omitempty"`
	DestAddress   string   `json:"destAddress,omitempty"`
	ChangeVout    int      `json:"changeVout,omitempty"`
	ChangeSats    uint64   `json:"changeSats,omitempty"`
	SignedBeefHex string   `json:"signedBeefHex,omitempty"`
}

// UncertainTxMeta captures candidate signed transaction details when a broadcast fails ambiguously
// so operators and chain reconciliation can inspect the exact txid and roll vault UTXO state forward
// if the transaction later proves confirmed on BSV.
type UncertainTxMeta struct {
	TxID          string
	DestAddress   string
	ChangeVout    int
	ChangeSats    uint64
	SignedBeefHex string
}

type persistedAllowanceState struct {
	AccountID           int64                      `json:"accountId"`
	OriginToken         string                     `json:"originToken"`
	ActiveEnvelope      *SignedPolicyEnvelope      `json:"activeEnvelope,omitempty"`
	ActiveDigestHex     string                     `json:"activeDigestHex,omitempty"`
	LastIssuedAt        int64                      `json:"lastIssuedAt"`
	LastNonce           string                     `json:"lastNonce,omitempty"`
	SpentTotal          int64                      `json:"spentTotal"`
	NextSeq             uint64                     `json:"nextSeq"`
	Frozen              bool                       `json:"frozen"`
	FreezeReason        string                     `json:"freezeReason,omitempty"`
	PeriodWindow        []periodEntry              `json:"periodWindow,omitempty"`
	RateWindow          []rateEntry                `json:"rateWindow,omitempty"`
	BurstWindow         []burstEntry               `json:"burstWindow,omitempty"`
	SeenDests           []seenDestEntry            `json:"seenDests,omitempty"`
	HeldReservations    map[uint64]HeldReservation `json:"heldReservations,omitempty"`
	HasAttendedEscalate bool                       `json:"hasAttendedEscalate,omitempty"`
}

// AllowanceSnapshot is the operator-facing read-only health/status view (BRC-181 §5.6 & §9).
type AllowanceSnapshot struct {
	AccountID             int64             `json:"accountId"`
	OriginToken           string            `json:"originToken"`
	PolicyDigestHex       string            `json:"policyDigestHex"`
	IssuedAt              int64             `json:"issuedAt"`
	Nonce                 string            `json:"nonce"`
	PerTxCap              int64             `json:"perTxCap"`
	MaxFee                int64             `json:"maxFee"`
	ExpiryEpoch           int64             `json:"expiryEpoch"`
	EscalateOverPerTx     bool              `json:"escalateOverPerTx"`
	EscalateOffAllowlist  bool              `json:"escalateOffAllowlist"`
	SpentTotal            int64             `json:"spentTotal"`
	TotalBudget           int64             `json:"totalBudget"`
	PeriodSpent           int64             `json:"periodSpent"`
	PeriodCap             int64             `json:"periodCap"`
	RateCount             int               `json:"rateCount"`
	RateLimit             int64             `json:"rateLimit"`
	Frozen                bool              `json:"frozen"`
	FreezeReason          string            `json:"freezeReason,omitempty"`
	ActiveReservations    []HeldReservation `json:"activeReservations,omitempty"`
	StaleReservations     []HeldReservation `json:"staleReservations,omitempty"`
	UncertainReservations []HeldReservation `json:"uncertainReservations,omitempty"`
}

// Reservation represents an atomically debited in-flight spend whose Commit/Rollback is idempotent
// and removes counters by unique `Seq` (never pop-last, BRC-181 §6).
type Reservation struct {
	allowance     *AgentAllowance
	Seq           uint64
	Debit         int64
	TotalPayout   int64
	FeeSats       int64
	TxHandle      any
	ReservedCoins []string
	settled       bool
	mu            sync.Mutex
}

// Commit marks the reservation settled after confirmed broadcast. Counters remain debited.
// Coins stay held until ReconcileReservation confirms the spent coin left the live UTXO set (§7).
func (r *Reservation) Commit(txid string) error {
	if r == nil || r.allowance == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.settled {
		return nil
	}
	r.settled = true
	return r.allowance.commitReservation(r.Seq, txid)
}

// MarkBroadcastUncertain fails closed on ambiguous broadcast (§7): keeps spent_total debited
// and coins reserved, settles the reservation, and returns ErrBroadcastUncertain.
func (r *Reservation) MarkBroadcastUncertain(cause error) error {
	return r.MarkBroadcastUncertainTx(UncertainTxMeta{}, cause)
}

// MarkBroadcastUncertainTx fails closed on ambiguous broadcast (§7) while durably recording the
// candidate signed txid and change metadata so BRC-326 `uncertain-delivery` UIs and chain
// reconciliation can inspect the exact transaction before any retry.
func (r *Reservation) MarkBroadcastUncertainTx(meta UncertainTxMeta, cause error) error {
	if r == nil || r.allowance == nil {
		return ErrBroadcastUncertain
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.settled {
		r.settled = true
		_ = r.allowance.markReservationUncertain(r.Seq, meta)
	}
	if cause != nil {
		return fmt.Errorf("%w: %w", ErrBroadcastUncertain, cause)
	}
	return ErrBroadcastUncertain
}

// Rollback atomically undoes ONLY this reservation's debits and window entries by `Seq` across
// spent_total, period, rate, burst, and seen-destinations, and releases reserved coins (§6/§7).
func (r *Reservation) Rollback(reason string) error {
	if r == nil || r.allowance == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.settled {
		return nil
	}
	r.settled = true
	return r.allowance.rollbackReservation(r.Seq, reason)
}

// AgentAllowanceOptions configures an AgentAllowance enforcement engine.
type AllowanceOptions struct {
	Store               PersistenceStore // REQUIRED per BRC-181 §6 Durability
	PinnedIssuerPubHex  string           // REQUIRED per BRC-181 §3.4
	AccountID           int64            // target isolated account ID (§3.1/§10)
	HasAttendedEscalate bool             // false by default: treat escalate_* as false (§5.2)
	AuditSink           func(AuditEvent) // optional isolated observability sink (§5.7)
	MonoNowMS           func() int64     // optional monotonic clock in ms (tests)
	WallNowSec          func() int64     // optional wall-clock epoch seconds for expiry_epoch (tests)
}

// AgentAllowance is the thread-safe, SQLite-persisted BRC-181 §5-§9 enforcement engine for one
// `(account_id, origin_token)` binding.
type AgentAllowance struct {
	mu           sync.Mutex
	store        PersistenceStore
	pinnedIssuer string
	accountID    int64
	hasAttended  bool
	auditSink    func(AuditEvent)

	monoBase   time.Time
	wallBaseMS int64
	monoNowFn  func() int64
	wallNowFn  func() int64

	state persistedAllowanceState
}

// OpenAllowance opens or initializes a durable BRC-181 allowance ledger for `env`, strictly verifying
// the signature against `opts.PinnedIssuerPubHex`, checking `account_id` isolation, claiming the
// envelope digest so one envelope cannot open two ledgers, and enforcing `(issued_at, nonce)` supersession.
func OpenAllowance(env *SignedPolicyEnvelope, opts AllowanceOptions) (*AgentAllowance, error) {
	if opts.Store == nil {
		return nil, errors.New("brc181: durable PersistenceStore is required (BRC-181 §6 refuses in-memory-only ledger)")
	}
	digestHex, err := VerifyPolicyEnvelope(env, opts.PinnedIssuerPubHex)
	if err != nil {
		return nil, err
	}
	if env.Payload.AccountID != opts.AccountID {
		return nil, fmt.Errorf("%w: envelope account_id=%d != target account_id=%d",
			ErrAccountMismatch, env.Payload.AccountID, opts.AccountID)
	}
	a := &AgentAllowance{
		store:        opts.Store,
		pinnedIssuer: strings.ToLower(strings.TrimSpace(opts.PinnedIssuerPubHex)),
		accountID:    opts.AccountID,
		hasAttended:  opts.HasAttendedEscalate,
		auditSink:    opts.AuditSink,
		monoBase:     time.Now(),
		wallBaseMS:   time.Now().UnixMilli(),
		monoNowFn:    opts.MonoNowMS,
		wallNowFn:    opts.WallNowSec,
	}
	raw, exists, err := opts.Store.LoadBRC181AllowanceState(opts.AccountID, env.Payload.OriginToken)
	if err != nil {
		return nil, fmt.Errorf("brc181: load persisted allowance state: %w", err)
	}
	if exists {
		if err := json.Unmarshal(raw, &a.state); err != nil {
			return nil, fmt.Errorf("brc181: corrupt persisted allowance state: %w", err)
		}
		if a.state.HeldReservations == nil {
			a.state.HeldReservations = make(map[uint64]HeldReservation)
		}
		// Reopening the EXACT same active envelope for its own existing ledger after a restart is valid;
		// presenting any different envelope must obey strict (issued_at, nonce) supersession AND never reuse another ledger's envelope!
		if a.state.ActiveDigestHex != digestHex {
			if err := a.applySupersessionLocked(env, digestHex); err != nil {
				return nil, err
			}
		}
		return a, nil
	}

	// Brand-new ledger: atomically claim envelope digest so one envelope can NEVER open two ledgers (§9).
	alreadyClaimed, err := opts.Store.ClaimBRC181Envelope(
		digestHex, opts.AccountID, env.Payload.OriginToken, env.Payload.IssuedAt, env.Payload.Nonce,
	)
	if err != nil {
		return nil, fmt.Errorf("brc181: claim policy envelope: %w", err)
	}
	if alreadyClaimed {
		return nil, fmt.Errorf("%w: digest %s", ErrPolicyReused, digestHex)
	}
	a.state = persistedAllowanceState{
		AccountID:           opts.AccountID,
		OriginToken:         env.Payload.OriginToken,
		ActiveEnvelope:      env,
		ActiveDigestHex:     digestHex,
		LastIssuedAt:        env.Payload.IssuedAt,
		LastNonce:           env.Payload.Nonce,
		HeldReservations:    make(map[uint64]HeldReservation),
		HasAttendedEscalate: opts.HasAttendedEscalate,
	}
	if err := a.persistLocked(); err != nil {
		return nil, fmt.Errorf("brc181: persist initial allowance state: %w", err)
	}
	return a, nil
}

// LoadExistingAllowance reloads an already-initialized durable allowance ledger from SQLite.
func LoadExistingAllowance(accountID int64, originToken string, opts AllowanceOptions) (*AgentAllowance, error) {
	if opts.Store == nil {
		return nil, errors.New("brc181: durable PersistenceStore is required")
	}
	raw, exists, err := opts.Store.LoadBRC181AllowanceState(accountID, originToken)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("brc181: no persisted allowance for account=%d origin=%q", accountID, originToken)
	}
	var st persistedAllowanceState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("brc181: corrupt allowance state: %w", err)
	}
	if st.ActiveEnvelope == nil {
		return nil, errors.New("brc181: persisted allowance missing active signed envelope")
	}
	if _, err := VerifyPolicyEnvelope(st.ActiveEnvelope, opts.PinnedIssuerPubHex); err != nil {
		return nil, err
	}
	if st.HeldReservations == nil {
		st.HeldReservations = make(map[uint64]HeldReservation)
	}
	return &AgentAllowance{
		store:        opts.Store,
		pinnedIssuer: strings.ToLower(strings.TrimSpace(opts.PinnedIssuerPubHex)),
		accountID:    accountID,
		hasAttended:  opts.HasAttendedEscalate,
		auditSink:    opts.AuditSink,
		monoBase:     time.Now(),
		wallBaseMS:   time.Now().UnixMilli(),
		monoNowFn:    opts.MonoNowMS,
		wallNowFn:    opts.WallNowSec,
		state:        st,
	}, nil
}

// SupersedePolicy verifies and loads a strictly newer policy envelope under `(issued_at, nonce)` total order (§9).
func (a *AgentAllowance) SupersedePolicy(env *SignedPolicyEnvelope) error {
	digestHex, err := VerifyPolicyEnvelope(env, a.pinnedIssuer)
	if err != nil {
		return err
	}
	if env.Payload.AccountID != a.accountID {
		return fmt.Errorf("%w: envelope account_id=%d != ledger account_id=%d", ErrAccountMismatch, env.Payload.AccountID, a.accountID)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if env.Payload.OriginToken != a.state.OriginToken {
		return fmt.Errorf("%w: origin_token %q != ledger origin %q", ErrPolicyMalformed, env.Payload.OriginToken, a.state.OriginToken)
	}
	return a.applySupersessionLocked(env, digestHex)
}

func (a *AgentAllowance) applySupersessionLocked(env *SignedPolicyEnvelope, digestHex string) error {
	if a.state.ActiveEnvelope != nil {
		if !Supersedes(env.Payload, a.state.ActiveEnvelope.Payload) {
			return fmt.Errorf("%w: candidate (%d, %s) <= current (%d, %s)",
				ErrPolicySuperseded, env.Payload.IssuedAt, env.Payload.Nonce, a.state.LastIssuedAt, a.state.LastNonce)
		}
	}
	alreadyClaimed, err := a.store.ClaimBRC181Envelope(
		digestHex, a.accountID, env.Payload.OriginToken, env.Payload.IssuedAt, env.Payload.Nonce,
	)
	if err != nil {
		return fmt.Errorf("brc181: claim superseding envelope: %w", err)
	}
	if alreadyClaimed {
		return fmt.Errorf("%w: digest %s", ErrPolicyReused, digestHex)
	}
	a.state.ActiveEnvelope = env
	a.state.ActiveDigestHex = digestHex
	a.state.LastIssuedAt = env.Payload.IssuedAt
	a.state.LastNonce = env.Payload.Nonce
	return a.persistLocked()
}

// SeedSpentTotal applies BRC-181 §8 chain-authoritative conservative seeding (`max(spent_total, chainNetOutflow)`).
func (a *AgentAllowance) SeedSpentTotal(chainNetOutflow int64) error {
	if chainNetOutflow <= 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if chainNetOutflow > a.state.SpentTotal {
		a.state.SpentTotal = chainNetOutflow
		return a.persistLocked()
	}
	return nil
}

// Freeze immediately latches the kill switch on disk so all in-flight and future spends fail at check 1 (§9).
func (a *AgentAllowance) Freeze(reason string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if strings.TrimSpace(reason) == "" {
		reason = "operator freeze"
	}
	a.state.Frozen = true
	a.state.FreezeReason = reason
	return a.persistLocked()
}

// Unfreeze clears a latched freeze as an attended operator action (§9).
func (a *AgentAllowance) Unfreeze() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.Frozen = false
	a.state.FreezeReason = ""
	return a.persistLocked()
}

// CheckFrozen re-checks the kill switch at the last safe pre-broadcast point (§7).
func (a *AgentAllowance) CheckFrozen() (bool, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state.Frozen, a.state.FreezeReason
}

// ReconcileReservation releases a held coin reservation once chain reconciliation resolves the tx (§7/§5.6).
// If confirmedOnChain is false and the reservation was uncertain, counters are rolled back cleanly.
func (a *AgentAllowance) ReconcileReservation(seq uint64, confirmedOnChain bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	hr, ok := a.state.HeldReservations[seq]
	if !ok {
		return nil
	}
	if !confirmedOnChain && hr.Uncertain {
		a.undoCountersBySeqLocked(seq, hr.Debit)
	}
	delete(a.state.HeldReservations, seq)
	return a.persistLocked()
}

// GetHeldReservation looks up one persisted held/uncertain reservation by its unique sequence ID.
func (a *AgentAllowance) GetHeldReservation(seq uint64) (HeldReservation, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	hr, ok := a.state.HeldReservations[seq]
	return hr, ok
}

// ActivePolicy returns a copy of the active verified PolicyRecord and its canonical SHA-256 digest.
func (a *AgentAllowance) ActivePolicy() (PolicyRecord, string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state.ActiveEnvelope == nil {
		return PolicyRecord{}, "", false
	}
	return a.state.ActiveEnvelope.Payload, a.state.ActiveDigestHex, true
}

// Snapshot returns current durable counters, freeze status, and stale reservations older than staleAfter (§5.6).
func (a *AgentAllowance) Snapshot(staleAfter time.Duration) AllowanceSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	nowMS := a.nowMonoMS()
	a.pruneLocked(nowMS)
	var periodSpent int64
	for _, e := range a.state.PeriodWindow {
		periodSpent += e.Debit
	}
	var active, stale, uncertain []HeldReservation
	for _, hr := range a.state.HeldReservations {
		active = append(active, hr)
		if hr.Uncertain {
			uncertain = append(uncertain, hr)
		}
		if staleAfter > 0 && (nowMS-hr.CreatedAtMS) >= staleAfter.Milliseconds() {
			stale = append(stale, hr)
		}
	}
	slices.SortFunc(active, func(x, y HeldReservation) int {
		if x.Seq < y.Seq {
			return -1
		}
		if x.Seq > y.Seq {
			return 1
		}
		return 0
	})
	slices.SortFunc(stale, func(x, y HeldReservation) int {
		if x.Seq < y.Seq {
			return -1
		}
		if x.Seq > y.Seq {
			return 1
		}
		return 0
	})
	slices.SortFunc(uncertain, func(x, y HeldReservation) int {
		if x.Seq < y.Seq {
			return -1
		}
		if x.Seq > y.Seq {
			return 1
		}
		return 0
	})
	pol := a.state.ActiveEnvelope.Payload
	return AllowanceSnapshot{
		AccountID:             a.accountID,
		OriginToken:           a.state.OriginToken,
		PolicyDigestHex:       a.state.ActiveDigestHex,
		IssuedAt:              pol.IssuedAt,
		Nonce:                 pol.Nonce,
		PerTxCap:              pol.PerTxCap,
		MaxFee:                pol.MaxFee,
		ExpiryEpoch:           pol.ExpiryEpoch,
		EscalateOverPerTx:     pol.EscalateOverPerTx,
		EscalateOffAllowlist:  pol.EscalateOffAllowlist,
		SpentTotal:            a.state.SpentTotal,
		TotalBudget:           pol.TotalBudget,
		PeriodSpent:           periodSpent,
		PeriodCap:             pol.PeriodCap,
		RateCount:             len(a.state.RateWindow),
		RateLimit:             pol.RateLimit,
		Frozen:                a.state.Frozen,
		FreezeReason:          a.state.FreezeReason,
		ActiveReservations:    active,
		StaleReservations:     stale,
		UncertainReservations: uncertain,
	}
}

// ReservedCoinsSnapshot returns the set of currently reserved outpoint keys for coin selection exclusion (§6).
func (a *AgentAllowance) ReservedCoinsSnapshot() map[string]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reservedCoinsMapLocked()
}

func (a *AgentAllowance) reservedCoinsMapLocked() map[string]bool {
	out := make(map[string]bool)
	for _, hr := range a.state.HeldReservations {
		for _, c := range hr.ReservedCoins {
			out[c] = true
		}
	}
	return out
}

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
