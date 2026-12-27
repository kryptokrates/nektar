package server

import (
	"context"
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

	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

const (
	kindKillSwitch    = "kill-switch"
	anchorPolicyKVKey = "anchor_policy_v1"
)

func restoreKillSwitchFromKV(mem *judge.Service) {
	if mem == nil || mem.Chain() == nil || mem.Chain().SpendGuard() == nil {
		return
	}
	var enabled bool
	if mem.LatestKeyedStateFrag(judge.PoliciesShard, kindKillSwitch, "default", &enabled) && enabled {
		mem.Chain().SpendGuard().EngageKillSwitch()
	}
}

func setKillSwitchState(mem *judge.Service, enabled bool) {
	if mem == nil {
		return
	}
	_ = mem.AppendKeyedStateFrag(context.Background(), judge.PoliciesShard, kindKillSwitch, "default", enabled)
	if mem.Chain() != nil && mem.Chain().SpendGuard() != nil {
		if enabled {
			mem.Chain().SpendGuard().EngageKillSwitch()
		} else {
			mem.Chain().SpendGuard().DisengageKillSwitch()
		}
	}
}

func killSwitchActive(mem *judge.Service) bool {
	if mem == nil {
		return false
	}
	if mem.Chain() != nil && mem.Chain().SpendGuard() != nil && mem.Chain().SpendGuard().KillSwitchActive() {
		return true
	}
	var enabled bool
	return mem.LatestKeyedStateFrag(judge.PoliciesShard, kindKillSwitch, "default", &enabled) && enabled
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
	st := AnchorPolicyState{Mode: "auto", CadenceSec: defaultAnchorCadenceSec()}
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
		URL  string `json:"url"`
		Host string `json:"host"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	target := firstNonEmpty(strings.TrimSpace(in.URL), strings.TrimSpace(in.Host))
	hubURL, discovered, err := a.disc.JoinHost(r.Context(), target)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a.publishTopicEvent("hubs", "joined", map[string]any{"url": hubURL})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": hubURL, "joinedHub": hubURL, "discovered": discovered})
}

func (a *App) handleLeaveHost(w http.ResponseWriter, r *http.Request) {
	u := firstNonEmpty(strings.TrimSpace(r.URL.Query().Get("url")), strings.TrimSpace(r.URL.Query().Get("host")))
	if u == "" && r.Body != nil && r.Body != http.NoBody {
		var in struct {
			URL  string `json:"url"`
			Host string `json:"host"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in) == nil {
			u = firstNonEmpty(strings.TrimSpace(in.URL), strings.TrimSpace(in.Host))
		}
	}
	if err := a.disc.LeaveHost(u); err != nil { //nolint:contextcheck // discovery.LeaveHost has no context parameter
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a.publishTopicEvent("hubs", "left", map[string]any{"url": u})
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
	writeJSON(w, http.StatusOK, rec)
}
