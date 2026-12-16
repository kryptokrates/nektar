package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar-core/store"
)

const (
	killSwitchKVKey   = "kill_switch"
	anchorPolicyKVKey = "anchor_policy_v1"
)

func restoreKillSwitchFromKV(mem *memory.Service) {
	if mem == nil || mem.DB() == nil || mem.Chain() == nil || mem.Chain().SpendGuard() == nil {
		return
	}
	if raw, ok, err := mem.DB().GetKV(killSwitchKVKey); err == nil && ok && strings.EqualFold(strings.TrimSpace(raw), "true") {
		mem.Chain().SpendGuard().EngageKillSwitch()
	}
}

func setKillSwitchState(mem *memory.Service, enabled bool) {
	if mem == nil {
		return
	}
	if mem.DB() != nil {
		val := "false"
		if enabled {
			val = "true"
		}
		_ = mem.DB().SetKV(killSwitchKVKey, val)
	}
	if mem.Chain() != nil && mem.Chain().SpendGuard() != nil {
		if enabled {
			mem.Chain().SpendGuard().EngageKillSwitch()
		} else {
			mem.Chain().SpendGuard().DisengageKillSwitch()
		}
	}
}

func killSwitchActive(mem *memory.Service) bool {
	if mem == nil {
		return false
	}
	if mem.Chain() != nil && mem.Chain().SpendGuard() != nil && mem.Chain().SpendGuard().KillSwitchActive() {
		return true
	}
	if mem.DB() != nil {
		if raw, ok, err := mem.DB().GetKV(killSwitchKVKey); err == nil && ok && strings.EqualFold(strings.TrimSpace(raw), "true") {
			return true
		}
	}
	return false
}

// AnchorPolicyState controls automatic vs manual batch-anchor cadence.
type AnchorPolicyState struct {
	Mode       string `json:"mode"` // auto | manual
	CadenceSec int64  `json:"cadenceSec"`
}

func defaultAnchorCadenceSec() int64 {
	if raw := strings.TrimSpace(os.Getenv("NEKTAR_ANCHOR_CADENCE_SEC")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return 20
}

func (a *App) getAnchorPolicy() AnchorPolicyState {
	defaultMode := "auto"
	if a.mem != nil && a.mem.Chain() != nil && a.mem.Chain().WalletMode() == "client" {
		sponsorEnv := strings.TrimSpace(os.Getenv("NEKTAR_NOTARIZE_URL"))
		if sponsorEnv == "" {
			sponsorEnv = strings.TrimSpace(os.Getenv("NEKTAR_SPONSOR_NOTARIZE_URL"))
		}
		if strings.EqualFold(sponsorEnv, "off") || strings.EqualFold(sponsorEnv, "none") {
			defaultMode = "manual"
		}
	}
	st := AnchorPolicyState{Mode: defaultMode, CadenceSec: defaultAnchorCadenceSec()}
	if a.mem == nil || a.mem.DB() == nil {
		return st
	}
	var saved AnchorPolicyState
	ok, err := a.mem.DB().GetJSON(anchorPolicyKVKey, &saved)
	if err != nil || !ok {
		return st
	}
	if saved.Mode == "manual" || saved.Mode == "auto" {
		st.Mode = saved.Mode
	}
	if saved.CadenceSec > 0 {
		st.CadenceSec = saved.CadenceSec
	}
	return st
}

func (a *App) handleAnchorPolicy(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode       string `json:"mode"`
		CadenceSec int64  `json:"cadenceSec,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	st := a.getAnchorPolicy()
	if strings.EqualFold(strings.TrimSpace(in.Mode), "manual") {
		st.Mode = "manual"
	} else {
		st.Mode = "auto"
	}
	if in.CadenceSec > 0 {
		st.CadenceSec = in.CadenceSec
	}
	if a.mem != nil && a.mem.DB() != nil {
		_ = a.mem.DB().SetJSON(anchorPolicyKVKey, st)
	}
	a.BroadcastDashboardEvent("anchor_policy")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "anchorPolicy": st})
}

func (a *App) handleHubsDirectory(w http.ResponseWriter, r *http.Request) {
	if a.disc == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"network":        a.mem.Chain().Network(),
			"hubs":           []any{},
			"connectedCount": 0,
			"totalCount":     0,
		})
		return
	}
	force := r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true"
	hubs := a.disc.ProbeHubCatalog(r.Context(), force)
	connectedCount := 0
	for _, h := range hubs {
		if h.Connected {
			connectedCount++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"network":        a.mem.Chain().Network(),
		"hubs":           hubs,
		"connectedCount": connectedCount,
		"totalCount":     len(hubs),
	})
}

func (a *App) handleJoinHost(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	hubURL, discovered, err := a.disc.JoinHost(r.Context(), in.URL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("host_joined")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": hubURL, "discovered": discovered})
}

func (a *App) handleLeaveHost(w http.ResponseWriter, r *http.Request) {
	u := strings.TrimSpace(r.URL.Query().Get("url"))
	if err := a.disc.LeaveHost(u); err != nil { //nolint:contextcheck // discovery.LeaveHost has no context parameter
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("host_left")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": u})
}

func (a *App) allowFaucetIP(r *http.Request) bool {
	return allowRateLimitedIP(&a.faucetMu, a.faucetIPs, &a.faucetLastPrune, extractClientIP(r), ipRateLimit{
		limit:     5,
		windowSec: 3600,
		maxKeys:   maxRateLimitKeys,
	})
}

func (a *App) handlePublicFaucet(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Hub == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "faucet is only served on Hub nodes"})
		return
	}
	if !a.allowFaucetIP(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "faucet rate limit exceeded for this IP — try again later"})
		return
	}
	var in struct {
		Address string `json:"address"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	txid, beefHex, sats, err := a.dripGuardedTestnetFaucet(r.Context(), r, in.Address)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "rate limit") || strings.Contains(err.Error(), "cooldown") {
			status = http.StatusTooManyRequests
		} else if strings.Contains(err.Error(), "cap reached") || strings.Contains(err.Error(), "reserve floor") {
			status = http.StatusServiceUnavailable
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "txid": txid, "beefHex": beefHex, "sats": sats})
}

type policyProfileSpec struct {
	MaxPerDeal  uint64
	MaxPerDay   uint64
	ZeroConfMax uint64
}

func lookupPolicyProfileDefaults(tier string) (policyProfileSpec, bool) {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "easy":
		return policyProfileSpec{MaxPerDeal: 5000, MaxPerDay: 50000, ZeroConfMax: 1000}, true
	case "standard", "":
		return policyProfileSpec{MaxPerDeal: 2000, MaxPerDay: 20000, ZeroConfMax: 250}, true
	case "secure":
		return policyProfileSpec{MaxPerDeal: 250, MaxPerDay: 2500, ZeroConfMax: 0}, true
	default:
		return policyProfileSpec{}, false
	}
}

func (a *App) buildActivePolicySummary(policies []store.OperatorPolicyRecord) map[string]any {
	var maxDeal, maxDay, zcMax uint64
	activeCount := 0
	var activeHash string
	for _, p := range policies {
		if !p.Active {
			continue
		}
		activeCount++
		if p.MaxPerDeal > maxDeal {
			maxDeal = p.MaxPerDeal
		}
		if p.MaxPerDay > maxDay {
			maxDay = p.MaxPerDay
		}
		if p.ZeroConfMax > zcMax {
			zcMax = p.ZeroConfMax
		}
		if activeHash == "" {
			activeHash = p.PolicyHash
		}
	}
	return map[string]any{
		"active":      activeCount > 0,
		"activeCount": activeCount,
		"policyHash":  activeHash,
		"maxPerDeal":  maxDeal,
		"maxPerDay":   maxDay,
		"zeroConfMax": zcMax,
		"killSwitch":  killSwitchActive(a.mem),
	}
}

func (a *App) handleActivePolicy(w http.ResponseWriter, _ *http.Request) {
	policies, _ := a.mem.DB().ListOperatorPolicies() //nolint:contextcheck // store.DB has no ctx
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"activePolicy": a.buildActivePolicySummary(policies),
	})
}

func (a *App) handlePolicyPreset(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Profile     string   `json:"profile,omitempty"` // easy | standard | secure
		Preset      string   `json:"preset,omitempty"`
		Roles       []string `json:"roles,omitempty"`
		Domains     []string `json:"domains,omitempty"`
		MaxPerDeal  uint64   `json:"maxPerDeal,omitempty"`
		MaxPerDay   uint64   `json:"maxPerDay,omitempty"`
		ZeroConfMax *uint64  `json:"zeroConfMax,omitempty"`
		KillSwitch  *bool    `json:"killSwitch,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if in.KillSwitch != nil {
		setKillSwitchState(a.mem, *in.KillSwitch)
	}
	if in.Profile == "" && in.Preset == "" && len(in.Roles) == 0 && len(in.Domains) == 0 && in.MaxPerDeal == 0 && in.MaxPerDay == 0 && in.ZeroConfMax == nil {
		policies, _ := a.mem.DB().ListOperatorPolicies() //nolint:contextcheck // store.DB has no ctx
		a.BroadcastDashboardEvent("policy_updated")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "activePolicy": a.buildActivePolicySummary(policies)})
		return
	}
	prof, ok := lookupPolicyProfileDefaults(in.Profile)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("unknown policy profile %q (use easy, standard, or secure)", in.Profile)})
		return
	}
	maxDeal := in.MaxPerDeal
	if maxDeal == 0 {
		maxDeal = prof.MaxPerDeal
	}
	maxDay := in.MaxPerDay
	if maxDay == 0 {
		maxDay = prof.MaxPerDay
	}
	zcMax := prof.ZeroConfMax
	if in.ZeroConfMax != nil {
		zcMax = *in.ZeroConfMax
	}
	roles := in.Roles
	if len(roles) == 0 {
		roles = []string{"operator"}
	}
	domains := in.Domains
	if len(domains) == 0 {
		domains = []string{"*"}
	}
	now := time.Now().Unix()
	polID := fmt.Sprintf("pol-%d-%d", now, time.Now().UnixNano()%1_000_000)
	h := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d|%d", polID, strings.Join(roles, ","), maxDeal, maxDay, zcMax)))
	rec := store.OperatorPolicyRecord{
		PolicyID:    polID,
		PolicyHash:  hex.EncodeToString(h[:]),
		Roles:       roles,
		Domains:     domains,
		MaxPerDeal:  maxDeal,
		MaxPerDay:   maxDay,
		ZeroConfMax: zcMax,
		ApprovedBy:  CallerLabelFromContext(r.Context()),
		ApprovedAt:  now,
		Active:      true,
	}
	if err := a.mem.DB().SaveOperatorPolicy(rec); err != nil { //nolint:contextcheck // store.DB has no ctx
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("policy_updated")
	writeJSON(w, http.StatusOK, rec)
}

func (a *App) handleApprovalDecision(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in struct {
		Approve bool `json:"approve"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	appr, err := a.mem.DB().DecideApproval(id, in.Approve) //nolint:contextcheck // store.DB.DecideApproval has no context parameter
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("approval_decided")
	writeJSON(w, http.StatusOK, map[string]any{"approval": appr})
}
