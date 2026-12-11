package market

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"maps"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/store"
)

// Sentinel errors returned by Policy spending checks.
var (
	ErrNilPolicy         = errors.New("market: nil policy")
	ErrKillSwitchEngaged = core.ErrKillSwitchEngaged
	ErrSellerBlocked     = errors.New("market: seller is blocked by policy")
	ErrDomainNotAllowed  = errors.New("market: domain not in policy allowedDomains")
	ErrExceedsMaxPerDeal = errors.New("market: deal price exceeds maxSatsPerDeal")
	ErrExceedsDailyCap   = errors.New("market: deal exceeds daily spending cap")
)

const (
	EscrowModeAuto      = "auto"
	EscrowModeAlways    = "always"
	EscrowModeOff       = "off"
	DefaultEscrowMinSat = uint64(500)
)

// Policy governs explicit operator spending/selling limits for opt-in Capsule trades,
// delegating emergency stop and on-chain daily cap enforcement to core.SpendGuard.
type Policy struct {
	mu                       sync.RWMutex
	db                       *store.DB
	spendGuard               *core.SpendGuard
	pinnedOperatorPub        string
	tamperedCount            int
	MaxSatsPerDeal           uint64
	MaxSatsPerDay            uint64
	MaxHubFeePerTxSats       uint64
	MaxHubFeePerDaySats      uint64
	ZeroConfMaxSats          uint64
	ZeroConfMaxAggregateSats uint64
	AutoEscrowAbove          uint64
	EscrowMode               string
	AllowedDomains           []string
	BlockedSellers           map[string]bool
	PreferredSellers         map[string]bool
	AllowSell                bool
	BuyerPolicyApproved      bool
	SellerPolicyApproved     bool
	ActivePolicyHash         string
	KillSwitch               bool
	dayKey                   string
	spentToday               uint64
	hubFeeToday              uint64
}

// PolicyProfile defines a preset operator spending tier.
type PolicyProfile struct {
	Name        string
	Roles       []string
	MaxPerDeal  uint64
	MaxPerDay   uint64
	ZeroConfMax uint64
}

// PolicyLimitsOverride overrides preset caps when approving a custom policy.
type PolicyLimitsOverride struct {
	MaxPerDeal  uint64  `json:"maxPerDeal,omitempty"`
	MaxPerDay   uint64  `json:"maxPerDay,omitempty"`
	ZeroConfMax *uint64 `json:"zeroConfMax,omitempty"`
}

// PolicyProfileDefaults returns canonical caps for preset tiers ("read-only", "low"/"secure", "standard"/"both", "easy", "high", "seller-only").
func PolicyProfileDefaults(tier string) (PolicyProfile, bool) {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "read-only", "readonly", "observer":
		return PolicyProfile{Name: "read-only", Roles: nil, MaxPerDeal: 0, MaxPerDay: 0, ZeroConfMax: 0}, true
	case "low", "cautious", "secure":
		return PolicyProfile{Name: "secure", Roles: []string{"buyer", "seller"}, MaxPerDeal: 250, MaxPerDay: 2_500, ZeroConfMax: 250}, true
	case "standard", "default", "balanced", "both":
		return PolicyProfile{Name: "standard", Roles: []string{"buyer", "seller"}, MaxPerDeal: 2_000, MaxPerDay: 20_000, ZeroConfMax: 1_000}, true
	case "buyer":
		return PolicyProfile{Name: "buyer", Roles: []string{"buyer"}, MaxPerDeal: 2_000, MaxPerDay: 20_000, ZeroConfMax: 1_000}, true
	case "easy":
		return PolicyProfile{Name: "easy", Roles: []string{"buyer", "seller"}, MaxPerDeal: 5_000, MaxPerDay: 50_000, ZeroConfMax: 2_500}, true
	case "high", "pro":
		return PolicyProfile{Name: "high", Roles: []string{"buyer", "seller"}, MaxPerDeal: 10_000, MaxPerDay: 100_000, ZeroConfMax: 2_500}, true
	case "seller-only", "seller":
		return PolicyProfile{Name: "seller-only", Roles: []string{"seller"}, MaxPerDeal: 0, MaxPerDay: 0, ZeroConfMax: 1_000}, true
	default:
		return PolicyProfile{}, false
	}
}

// DefaultPolicy returns safe fail-closed defaults for opt-in manual Capsule trades.
// Counterparty 0-conf and autonomous buying/selling remain disabled until explicitly approved.
func DefaultPolicy() *Policy {
	return &Policy{
		MaxSatsPerDeal:           5_000,
		MaxSatsPerDay:            25_000,
		MaxHubFeePerTxSats:       250,
		MaxHubFeePerDaySats:      2_500,
		ZeroConfMaxSats:          0,
		ZeroConfMaxAggregateSats: 0,
		AutoEscrowAbove:          DefaultEscrowMinSat,
		EscrowMode:               EscrowModeAuto,
		BlockedSellers:           make(map[string]bool),
		PreferredSellers:         make(map[string]bool),
		AllowSell:                false,
		dayKey:                   time.Now().UTC().Format("2006-01-02"),
	}
}

const killSwitchKVKey = "market_kill_switch"

// AttachDB binds SQLite persistence to Policy and hydrates any active operator policy and persisted kill switch.
func (p *Policy) AttachDB(db *store.DB) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.db = db
	if db != nil {
		if v, ok, _ := db.GetKV(killSwitchKVKey); ok && (v == "1" || strings.EqualFold(v, "true")) {
			p.KillSwitch = true
			if p.spendGuard != nil {
				p.spendGuard.EngageKillSwitch()
			}
		}
	}
	p.mu.Unlock()
	if db != nil {
		_ = p.Refresh()
	}
}

// AttachSpendGuard binds core.SpendGuard as the authoritative kill-switch & daily-cap enforcer.
func (p *Policy) AttachSpendGuard(sg *core.SpendGuard) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.spendGuard = sg
	if sg != nil && p.KillSwitch {
		sg.EngageKillSwitch()
	}
	p.mu.Unlock()
}

// SetPinnedOperatorPub pins the secp256k1 operator pubkey required to verify signed operator policies.
func (p *Policy) SetPinnedOperatorPub(pubHex string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.pinnedOperatorPub = strings.ToLower(strings.TrimSpace(pubHex))
	p.mu.Unlock()
}

// TamperedPoliciesCount returns the number of rejected tampered operator policy rows observed on Refresh.
func (p *Policy) TamperedPoliciesCount() int {
	if p == nil {
		return 0
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.tamperedCount
}

// SetKillSwitch engages or disengages the operator emergency stop across Policy, SQLite KV, and core.SpendGuard.
func (p *Policy) SetKillSwitch(engaged bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.KillSwitch = engaged
	sg := p.spendGuard
	db := p.db
	p.mu.Unlock()
	if db != nil {
		val := "0"
		if engaged {
			val = "1"
		}
		_ = db.SetKV(killSwitchKVKey, val)
	}
	if sg != nil {
		if engaged {
			sg.EngageKillSwitch()
		} else {
			sg.DisengageKillSwitch()
		}
	}
}

// IsKillSwitchEngaged reports whether Policy or core.SpendGuard kill switch is engaged.
func (p *Policy) IsKillSwitchEngaged() bool {
	if p == nil {
		return true
	}
	p.mu.RLock()
	k := p.KillSwitch
	sg := p.spendGuard
	p.mu.RUnlock()
	if k {
		return true
	}
	if sg != nil && sg.KillSwitchActive() {
		return true
	}
	return false
}

// SetEscrowMode updates the escrow policy mode and threshold safely under p.mu.
func (p *Policy) SetEscrowMode(mode string, autoAbove uint64) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.EscrowMode = strings.ToLower(strings.TrimSpace(mode))
	p.AutoEscrowAbove = autoAbove
	p.mu.Unlock()
}

// ShouldUseEscrow reports whether a deal of priceSats should settle via DisclosureSale escrow.
func (p *Policy) ShouldUseEscrow(priceSats uint64) bool {
	if p == nil {
		return priceSats >= DefaultEscrowMinSat
	}
	p.mu.RLock()
	mode := strings.ToLower(strings.TrimSpace(p.EscrowMode))
	thresh := p.AutoEscrowAbove
	p.mu.RUnlock()
	switch mode {
	case EscrowModeAlways:
		return true
	case EscrowModeOff:
		return false
	default:
		if thresh == 0 {
			thresh = DefaultEscrowMinSat
		}
		return priceSats >= thresh
	}
}

// IsBlockedSeller reports whether sellerPub is explicitly blocked.
func (p *Policy) IsBlockedSeller(sellerPub string) bool {
	if p == nil || strings.TrimSpace(sellerPub) == "" {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.BlockedSellers[strings.ToLower(strings.TrimSpace(sellerPub))] || p.BlockedSellers[sellerPub]
}

// IsPreferredSeller reports whether sellerPub is explicitly preferred.
func (p *Policy) IsPreferredSeller(sellerPub string) bool {
	if p == nil || strings.TrimSpace(sellerPub) == "" {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.PreferredSellers[strings.ToLower(strings.TrimSpace(sellerPub))] || p.PreferredSellers[sellerPub]
}

// ZeroConfLimits returns (maxPerTx, maxAggregate, maxUnconfirmedAncestors) ceilings for 0-conf settlement.
func (p *Policy) ZeroConfLimits() (uint64, uint64, int) {
	if p == nil {
		return 0, 0, 25
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	per := p.ZeroConfMaxSats
	agg := p.ZeroConfMaxAggregateSats
	if per > 0 && agg == 0 {
		agg = max(per*10, 10_000)
	}
	return per, agg, 25
}

// BuyerApproved reports whether an active operator buyer policy allows buying.
func (p *Policy) BuyerApproved() bool {
	if p == nil {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.BuyerPolicyApproved
}

// SellerApproved reports whether an active operator seller policy allows selling.
func (p *Policy) SellerApproved() bool {
	if p == nil {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.AllowSell && p.SellerPolicyApproved
}

func (p *Policy) rollDayLocked() {
	today := time.Now().UTC().Format("2006-01-02")
	if today > p.dayKey {
		p.dayKey = today
		p.spentToday = 0
		p.hubFeeToday = 0
	}
}

// CanSpend validates per-deal, daily, seller, and kill-switch checks without mutating spend counters.
func (p *Policy) CanSpend(sellerPub string, priceSats uint64) error {
	return p.CanSpendForDomains(sellerPub, nil, priceSats)
}

// CanSpendForDomains validates kill switch, seller blocklist, domain allowlist, per-deal cap, and daily cap.
func (p *Policy) CanSpendForDomains(sellerPub string, domains []string, priceSats uint64) error {
	if p == nil {
		return ErrNilPolicy
	}
	if p.IsKillSwitchEngaged() {
		return ErrKillSwitchEngaged
	}
	p.mu.RLock()
	defer p.mu.RUnlock()

	if sellerPub != "" && (p.BlockedSellers[strings.ToLower(strings.TrimSpace(sellerPub))] || p.BlockedSellers[sellerPub]) {
		return ErrSellerBlocked
	}
	if len(p.AllowedDomains) > 0 && len(domains) > 0 && !domainSlicesOverlap(p.AllowedDomains, domains) {
		return ErrDomainNotAllowed
	}
	if priceSats > 0 && (p.MaxSatsPerDeal == 0 || priceSats > p.MaxSatsPerDeal) {
		return fmt.Errorf("%w: %d > %d", ErrExceedsMaxPerDeal, priceSats, p.MaxSatsPerDeal)
	}
	spent := p.spentToday
	if p.dayKey != time.Now().UTC().Format("2006-01-02") {
		spent = 0
	}
	if p.db != nil {
		if dbSpent, err := p.db.DailySpend("market_daily_spend"); err == nil && dbSpent > spent {
			spent = dbSpent
		}
	}
	if priceSats > 0 && (p.MaxSatsPerDay == 0 || spent+priceSats > p.MaxSatsPerDay) {
		return fmt.Errorf("%w: spent=%d + %d > %d", ErrExceedsDailyCap, spent, priceSats, p.MaxSatsPerDay)
	}
	if p.spendGuard != nil {
		if err := p.spendGuard.Check(0, priceSats); err != nil {
			return err
		}
	}
	return nil
}

// RecordSpend records a settled satoshi spend into Policy's daily counter.
func (p *Policy) RecordSpend(sats uint64) {
	if p == nil || sats == 0 {
		return
	}
	p.mu.Lock()
	p.rollDayLocked()
	p.spentToday += sats
	p.mu.Unlock()
}

// CanPayHubFee validates a LightBSV Hub posting fee against per-tx and daily fee caps.
func (p *Policy) CanPayHubFee(_ string, sats uint64) error {
	if p == nil {
		return ErrNilPolicy
	}
	if p.IsKillSwitchEngaged() {
		return ErrKillSwitchEngaged
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.MaxHubFeePerTxSats > 0 && sats > p.MaxHubFeePerTxSats {
		return fmt.Errorf("market: hub fee %d exceeds per-tx cap %d", sats, p.MaxHubFeePerTxSats)
	}
	used := p.hubFeeToday
	if p.dayKey != time.Now().UTC().Format("2006-01-02") {
		used = 0
	}
	if p.MaxHubFeePerDaySats > 0 && used+sats > p.MaxHubFeePerDaySats {
		return fmt.Errorf("market: hub fee %d + %d exceeds daily cap %d", used, sats, p.MaxHubFeePerDaySats)
	}
	return nil
}

// RecordHubFeeSpend records a paid Hub posting fee against the daily fee counter.
func (p *Policy) RecordHubFeeSpend(sats uint64) {
	if p == nil || sats == 0 {
		return
	}
	p.mu.Lock()
	p.rollDayLocked()
	p.hubFeeToday += sats
	p.mu.Unlock()
}

// Snapshot returns the current atomic policy ceilings and state flags.
func (p *Policy) Snapshot() (kill bool, maxDeal, maxDay, zeroConfMax, spent uint64, buyerOK, sellerOK bool) {
	if p == nil {
		return true, 0, 0, 0, 0, false, false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	spent = p.spentToday
	if p.dayKey != time.Now().UTC().Format("2006-01-02") {
		spent = 0
	}
	if p.db != nil {
		if dbSpent, err := p.db.DailySpend("market_daily_spend"); err == nil && dbSpent > spent {
			spent = dbSpent
		}
	}
	kill = p.KillSwitch || (p.spendGuard != nil && p.spendGuard.KillSwitchActive())
	buyerOK = p.BuyerPolicyApproved
	sellerOK = p.AllowSell && p.SellerPolicyApproved
	return kill, p.MaxSatsPerDeal, p.MaxSatsPerDay, p.ZeroConfMaxSats, spent, buyerOK, sellerOK
}

// SnapshotMap returns a JSON-friendly read-only summary of Policy state.
func (p *Policy) SnapshotMap() map[string]any {
	if p == nil {
		return map[string]any{}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	blocked := make([]string, 0, len(p.BlockedSellers))
	for k, v := range p.BlockedSellers {
		if v {
			blocked = append(blocked, k)
		}
	}
	sort.Strings(blocked)
	preferred := make([]string, 0, len(p.PreferredSellers))
	for k, v := range p.PreferredSellers {
		if v {
			preferred = append(preferred, k)
		}
	}
	sort.Strings(preferred)
	spent := p.spentToday
	if p.db != nil {
		if dbSpent, err := p.db.DailySpend("market_daily_spend"); err == nil && dbSpent > spent {
			spent = dbSpent
		}
	}
	killActive := p.KillSwitch || (p.spendGuard != nil && p.spendGuard.KillSwitchActive())
	return map[string]any{
		"maxSatsPerDeal":           p.MaxSatsPerDeal,
		"maxSatsPerDay":            p.MaxSatsPerDay,
		"spentTodaySats":           spent,
		"zeroConfMaxSats":          p.ZeroConfMaxSats,
		"zeroConfMaxAggregateSats": p.ZeroConfMaxAggregateSats,
		"escrowMode":               p.EscrowMode,
		"autoEscrowAbove":          p.AutoEscrowAbove,
		"allowedDomains":           append([]string(nil), p.AllowedDomains...),
		"blockedSellers":           blocked,
		"preferredSellers":         preferred,
		"allowSell":                p.AllowSell,
		"buyerApproved":            p.BuyerPolicyApproved,
		"sellerApproved":           p.AllowSell && p.SellerPolicyApproved,
		"activePolicyHash":         p.ActivePolicyHash,
		"killSwitch":               killActive,
	}
}

// ComputeOperatorPolicyHash computes the deterministic SHA-256 digest of an OperatorPolicyRecord.
func ComputeOperatorPolicyHash(rec store.OperatorPolicyRecord) string {
	roles := append([]string(nil), rec.Roles...)
	sort.Strings(roles)
	doms := append([]string(nil), rec.Domains...)
	sort.Strings(doms)
	h := sha256.New()
	_, _ = h.Write([]byte("nektar:operator-policy:v2:"))
	_, _ = h.Write([]byte(rec.PolicyID + "|"))
	_, _ = h.Write([]byte(strings.Join(roles, ",") + "|"))
	_, _ = h.Write([]byte(strings.Join(doms, ",") + "|"))
	_, _ = h.Write([]byte(strconv.FormatUint(rec.MaxPerDeal, 10) + "|"))
	_, _ = h.Write([]byte(strconv.FormatUint(rec.MaxPerDay, 10) + "|"))
	_, _ = h.Write([]byte(strconv.FormatUint(rec.ZeroConfMax, 10) + "|"))
	_, _ = h.Write([]byte(rec.ApprovedBy + "|"))
	_, _ = h.Write([]byte(strconv.FormatInt(rec.ApprovedAt, 10)))
	return hex.EncodeToString(h.Sum(nil))
}

// Refresh reloads active operator policies from SQLite and applies tamper-checked limits.
func (p *Policy) Refresh() error {
	if p == nil {
		return ErrNilPolicy
	}
	p.mu.RLock()
	db := p.db
	p.mu.RUnlock()
	if db == nil {
		return nil
	}
	return SyncPolicyFromDB(db, p)
}

// SyncPolicyFromDB loads active OperatorPolicyRecords from SQLite, verifies their hashes/signatures,
// and updates Policy + core.SpendGuard ceilings.
func SyncPolicyFromDB(db *store.DB, pol *Policy) error {
	if db == nil || pol == nil {
		return nil
	}
	allRecs, err := db.ListOperatorPolicies()
	if err != nil {
		return err
	}
	var recs []store.OperatorPolicyRecord
	for _, r := range allRecs {
		if r.Active && r.RevokedAt == 0 {
			recs = append(recs, r)
		}
	}
	pol.mu.Lock()
	defer pol.mu.Unlock()

	if len(recs) == 0 {
		if len(allRecs) > 0 {
			// All persisted operator policies were revoked: fail closed to zero caps.
			pol.BuyerPolicyApproved = false
			pol.SellerPolicyApproved = false
			pol.AllowSell = false
			pol.MaxSatsPerDeal = 0
			pol.MaxSatsPerDay = 0
			pol.ZeroConfMaxSats = 0
			pol.ActivePolicyHash = "revoked"
		}
		return nil
	}
	tampered := 0
	var chosen *store.OperatorPolicyRecord
	for i := range recs {
		r := recs[i]
		if r.PolicyHash != "" {
			want := ComputeOperatorPolicyHash(r)
			if !strings.EqualFold(r.PolicyHash, want) {
				tampered++
				log.Printf("market: rejected tampered operator policy %s", r.PolicyID)
				continue
			}
		}
		if pol.pinnedOperatorPub != "" {
			if !strings.EqualFold(strings.TrimSpace(r.OperatorPub), pol.pinnedOperatorPub) || r.OperatorSig == "" {
				tampered++
				continue
			}
			digest, dErr := hex.DecodeString(r.PolicyHash)
			sig, sErr := hex.DecodeString(r.OperatorSig)
			if dErr != nil || sErr != nil || core.FastVerifyStrictBytes(pol.pinnedOperatorPub, sig, digest) != nil {
				tampered++
				continue
			}
		}
		cp := r
		chosen = &cp
		break
	}
	pol.tamperedCount = tampered
	if chosen == nil {
		// Fail closed if all active DB policies failed tamper verification.
		if tampered > 0 {
			pol.BuyerPolicyApproved = false
			pol.SellerPolicyApproved = false
			pol.AllowSell = false
			pol.MaxSatsPerDeal = 0
			pol.MaxSatsPerDay = 0
			pol.ActivePolicyHash = "tampered"
		}
		return nil
	}
	pol.MaxSatsPerDeal = chosen.MaxPerDeal
	pol.MaxSatsPerDay = chosen.MaxPerDay
	pol.ZeroConfMaxSats = chosen.ZeroConfMax
	if chosen.ZeroConfMax == 0 {
		pol.ZeroConfMaxAggregateSats = 0
	}
	pol.AllowedDomains = append([]string(nil), chosen.Domains...)
	pol.ActivePolicyHash = chosen.PolicyHash
	pol.BuyerPolicyApproved = false
	pol.SellerPolicyApproved = false
	for _, role := range chosen.Roles {
		switch strings.ToLower(strings.TrimSpace(role)) {
		case "buyer":
			pol.BuyerPolicyApproved = true
		case "seller":
			pol.SellerPolicyApproved = true
		}
	}
	pol.AllowSell = pol.SellerPolicyApproved
	return nil
}

// ApprovePolicyPreset persists a preset operator spending profile into SQLite and updates pol.
func ApprovePolicyPreset(db *store.DB, pol *Policy, preset string, domains []string, approvedBy string) (store.OperatorPolicyRecord, error) {
	return ApprovePolicyCustom(db, pol, preset, domains, nil, approvedBy)
}

// ApprovePolicyPresetSigned persists a preset operator policy signed by signDigest(ctx, digest32) -> DER sig.
func ApprovePolicyPresetSigned(
	ctx context.Context,
	db *store.DB,
	pol *Policy,
	preset string,
	domains []string,
	approvedBy string,
	limits *PolicyLimitsOverride,
	operatorPubHex string,
	signDigest func(context.Context, []byte) ([]byte, error),
) (store.OperatorPolicyRecord, error) {
	rec, err := buildOperatorPolicyRecord(preset, domains, limits, approvedBy)
	if err != nil {
		return store.OperatorPolicyRecord{}, err
	}
	if operatorPubHex != "" && signDigest != nil {
		digest, _ := hex.DecodeString(rec.PolicyHash)
		sig, sErr := signDigest(ctx, digest)
		if sErr != nil {
			return store.OperatorPolicyRecord{}, sErr
		}
		rec.OperatorPub = strings.ToLower(strings.TrimSpace(operatorPubHex))
		rec.OperatorSig = hex.EncodeToString(sig)
	}
	if db != nil {
		if err := db.SaveOperatorPolicy(rec); err != nil {
			return store.OperatorPolicyRecord{}, err
		}
	}
	if pol != nil {
		_ = SyncPolicyFromDB(db, pol)
	}
	return rec, nil
}

// ApprovePolicyCustom persists an operator spending profile with optional cap overrides.
func ApprovePolicyCustom(
	db *store.DB,
	pol *Policy,
	preset string,
	domains []string,
	limits *PolicyLimitsOverride,
	approvedBy string,
) (store.OperatorPolicyRecord, error) {
	rec, err := buildOperatorPolicyRecord(preset, domains, limits, approvedBy)
	if err != nil {
		return store.OperatorPolicyRecord{}, err
	}
	if db != nil {
		if err := db.SaveOperatorPolicy(rec); err != nil {
			return store.OperatorPolicyRecord{}, err
		}
	}
	if pol != nil {
		if db != nil {
			_ = SyncPolicyFromDB(db, pol)
		} else {
			pol.mu.Lock()
			pol.MaxSatsPerDeal = rec.MaxPerDeal
			pol.MaxSatsPerDay = rec.MaxPerDay
			pol.ZeroConfMaxSats = rec.ZeroConfMax
			if rec.ZeroConfMax == 0 {
				pol.ZeroConfMaxAggregateSats = 0
			}
			pol.AllowedDomains = append([]string(nil), rec.Domains...)
			pol.ActivePolicyHash = rec.PolicyHash
			pol.BuyerPolicyApproved = false
			pol.SellerPolicyApproved = false
			for _, role := range rec.Roles {
				if role == "buyer" {
					pol.BuyerPolicyApproved = true
				}
				if role == "seller" {
					pol.SellerPolicyApproved = true
				}
			}
			pol.AllowSell = pol.SellerPolicyApproved
			pol.mu.Unlock()
		}
	}
	return rec, nil
}

func buildOperatorPolicyRecord(preset string, domains []string, limits *PolicyLimitsOverride, approvedBy string) (store.OperatorPolicyRecord, error) {
	if strings.TrimSpace(preset) == "" {
		preset = "standard"
	}
	prof, ok := PolicyProfileDefaults(preset)
	if !ok {
		return store.OperatorPolicyRecord{}, fmt.Errorf("market: unknown policy preset %q", preset)
	}
	maxDeal := prof.MaxPerDeal
	maxDay := prof.MaxPerDay
	zeroConf := prof.ZeroConfMax
	if limits != nil {
		if limits.MaxPerDeal > 0 {
			maxDeal = limits.MaxPerDeal
		}
		if limits.MaxPerDay > 0 {
			maxDay = limits.MaxPerDay
		}
		if limits.ZeroConfMax != nil {
			zeroConf = *limits.ZeroConfMax
		}
	}
	if approvedBy == "" {
		approvedBy = "operator"
	}
	normDoms := make([]string, 0, len(domains))
	seen := make(map[string]bool, len(domains))
	for _, d := range domains {
		if d = strings.ToLower(strings.TrimSpace(d)); d != "" && !seen[d] {
			seen[d] = true
			normDoms = append(normDoms, d)
		}
	}
	now := time.Now().Unix()
	rec := store.OperatorPolicyRecord{
		PolicyID:    fmt.Sprintf("pol-%s-%d", prof.Name, time.Now().UnixNano()),
		Roles:       append([]string(nil), prof.Roles...),
		Domains:     normDoms,
		MaxPerDeal:  maxDeal,
		MaxPerDay:   maxDay,
		ZeroConfMax: zeroConf,
		Active:      true,
		ApprovedBy:  approvedBy,
		ApprovedAt:  now,
	}
	rec.PolicyHash = ComputeOperatorPolicyHash(rec)
	return rec, nil
}

// Clone returns a thread-safe deep copy of Policy.
func (p *Policy) Clone() *Policy {
	if p == nil {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	cp := &Policy{
		db:                       p.db,
		spendGuard:               p.spendGuard,
		pinnedOperatorPub:        p.pinnedOperatorPub,
		MaxSatsPerDeal:           p.MaxSatsPerDeal,
		MaxSatsPerDay:            p.MaxSatsPerDay,
		MaxHubFeePerTxSats:       p.MaxHubFeePerTxSats,
		MaxHubFeePerDaySats:      p.MaxHubFeePerDaySats,
		ZeroConfMaxSats:          p.ZeroConfMaxSats,
		ZeroConfMaxAggregateSats: p.ZeroConfMaxAggregateSats,
		AutoEscrowAbove:          p.AutoEscrowAbove,
		EscrowMode:               p.EscrowMode,
		AllowedDomains:           append([]string(nil), p.AllowedDomains...),
		BlockedSellers:           make(map[string]bool, len(p.BlockedSellers)),
		PreferredSellers:         make(map[string]bool, len(p.PreferredSellers)),
		AllowSell:                p.AllowSell,
		BuyerPolicyApproved:      p.BuyerPolicyApproved,
		SellerPolicyApproved:     p.SellerPolicyApproved,
		ActivePolicyHash:         p.ActivePolicyHash,
		KillSwitch:               p.KillSwitch,
		dayKey:                   p.dayKey,
		spentToday:               p.spentToday,
		hubFeeToday:              p.hubFeeToday,
	}
	maps.Copy(cp.BlockedSellers, p.BlockedSellers)
	maps.Copy(cp.PreferredSellers, p.PreferredSellers)
	return cp
}

func domainSlicesOverlap(allowed, target []string) bool {
	if len(allowed) == 0 {
		return true
	}
	set := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "*" {
			return true
		}
		if a != "" {
			set[a] = true
		}
	}
	for _, t := range target {
		if set[strings.ToLower(strings.TrimSpace(t))] {
			return true
		}
	}
	return false
}
