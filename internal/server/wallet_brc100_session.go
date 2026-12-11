package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/memory"
	nwallet "github.com/kryptokrates/nektar/internal/wallet"
)

const brc100SessionKVKey = "brc100_ui_session_v1"

type brc100SessionRecord struct {
	Provider               string `json:"provider,omitempty"`
	Endpoint               string `json:"endpoint,omitempty"`
	DesktopProbed          bool   `json:"desktopProbed,omitempty"`
	WalletNetwork          string `json:"walletNetwork,omitempty"`
	IdentityPubKey         string `json:"identityPubKey,omitempty"`
	Disconnected           bool   `json:"disconnected,omitempty"`
	LastConnectedAt        int64  `json:"lastConnectedAt,omitempty"`
	IdentityMismatch       bool   `json:"identityMismatch,omitempty"`
	IdentityMismatchReason string `json:"identityMismatchReason,omitempty"`
}

// Brc100WalletState exposes live BRC-100 wallet status for the dashboard HeaderBar and WalletSheet.
type Brc100WalletState struct {
	CustodyMode            string  `json:"custodyMode"`
	Connected              bool    `json:"connected"`
	Provider               *string `json:"provider"`
	Endpoint               string  `json:"endpoint"`
	IdentityPubKey         *string `json:"identityPubKey"`
	WalletNetwork          *string `json:"walletNetwork"`
	NetworkMatched         bool    `json:"networkMatched"`
	ReadOnlySats           uint64  `json:"readOnlySats"`
	ConfirmedSats          uint64  `json:"confirmedSats"`
	LastConnectedAt        *int64  `json:"lastConnectedAt,omitempty"`
	BfingerHandle          *string `json:"bfingerHandle,omitempty"`
	BfingerDomain          *string `json:"bfingerDomain,omitempty"`
	IdentityPinned         bool    `json:"identityPinned"`
	PinnedIdentityPub      *string `json:"pinnedIdentityPub,omitempty"`
	IdentityMismatch       bool    `json:"identityMismatch"`
	IdentityMismatchReason string  `json:"identityMismatchReason,omitempty"`
}

func shortPubPreview(hexStr string) string {
	s := strings.TrimSpace(hexStr)
	if len(s) <= 16 {
		return s
	}
	return s[:10] + "…" + s[len(s)-6:]
}

func (a *App) checkPinnedDesktopIdentity(gotPub string) (bool, string) {
	if a.mem == nil || a.mem.Chain() == nil {
		return false, ""
	}
	ch := a.mem.Chain()
	if !ch.IsIdentityPinned() {
		return false, ""
	}
	want := strings.ToLower(strings.TrimSpace(ch.PinnedIdentityPub()))
	got := strings.ToLower(strings.TrimSpace(gotPub))
	if want == "" || got == "" || want == got {
		return false, ""
	}
	who := shortPubPreview(want)
	if h := strings.TrimSpace(ch.PinnedHandle()); h != "" {
		who = fmt.Sprintf("%s (%s)", h, who)
	}
	return true, fmt.Sprintf("BSV Desktop identity key mismatch: workspace is pinned to %s, but BSV Desktop is unlocked as %s — switch BSV Desktop profile or use a separate --data-dir.", who, shortPubPreview(got))
}

func (a *App) hydrateDesktopHandleBestEffort(ctx context.Context) {
	if a.disc == nil {
		return
	}
	hCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	_, _ = a.disc.HydrateHandleFromChainCtx(hCtx)
}

func normalizeBrcNet(net string) string {
	low := strings.ToLower(strings.TrimSpace(net))
	if low == "main" || low == "mainnet" {
		return "main"
	}
	return "testnet"
}

func isLoopbackEndpointURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func isDefaultDesktopWireEndpoint(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return false
	}
	port := u.Port()
	return port == "2121" || port == "3321"
}

func (a *App) loadBrc100Session() brc100SessionRecord {
	var rec brc100SessionRecord
	if a.mem == nil || a.mem.DB() == nil {
		return rec
	}
	_, _ = a.mem.DB().GetJSON(brc100SessionKVKey, &rec)
	return rec
}

func (a *App) saveBrc100Session(rec brc100SessionRecord) error {
	if a.mem == nil || a.mem.DB() == nil {
		return nil
	}
	return a.mem.DB().SetJSON(brc100SessionKVKey, rec)
}

const brc100DesktopProbeTTL = 2 * time.Second

// refreshDesktopBrc100Session re-probes a connected local BRC-100 desktop wallet (BSV Desktop /
// Metanet Desktop) so switching networks inside the desktop wallet updates Nektar immediately.
func (a *App) refreshDesktopBrc100Session(ctx context.Context, force bool) {
	ch := a.mem.Chain()
	sess := a.loadBrc100Session()
	if sess.Disconnected || (!sess.DesktopProbed && ch.WalletMode() != "client") {
		return
	}
	endpoint := firstNonEmpty(sess.Endpoint, nwallet.DefaultDesktopWireURL)
	if !isLoopbackEndpointURL(endpoint) {
		return
	}
	if (ch.Network() == "memory" || ch.Network() == "regtest") && isDefaultDesktopWireEndpoint(endpoint) {
		return
	}

	a.brcProbeMu.Lock()
	if !force && time.Since(a.brcProbeAt) < brc100DesktopProbeTTL {
		a.brcProbeMu.Unlock()
		return
	}
	a.brcProbeAt = time.Now()
	a.brcProbeMu.Unlock()

	probe := nwallet.ProbeDesktopWallet(ctx, endpoint)
	if probe.Available {
		nextNet := normalizeBrcNet(probe.Network)
		nextPub := firstNonEmpty(probe.IdentityPub, sess.IdentityPubKey, ch.IdentityPubHex())
		mismatch, mismatchReason := a.checkPinnedDesktopIdentity(probe.IdentityPub)
		changed := !sess.DesktopProbed ||
			sess.WalletNetwork != nextNet ||
			sess.IdentityPubKey != nextPub ||
			sess.IdentityMismatch != mismatch ||
			sess.IdentityMismatchReason != mismatchReason
		if changed {
			sess.DesktopProbed = true
			sess.WalletNetwork = nextNet
			sess.IdentityPubKey = nextPub
			sess.IdentityMismatch = mismatch
			sess.IdentityMismatchReason = mismatchReason
			sess.LastConnectedAt = time.Now().UnixMilli()
			_ = a.saveBrc100Session(sess)
		}
		return
	}
	if ch.WalletMode() != "client" && !ch.IsIdentityPinned() && sess.DesktopProbed {
		sess.DesktopProbed = false
		sess.Provider = "Embedded BRC-100"
		sess.WalletNetwork = normalizeBrcNet(ch.Network())
		sess.IdentityPubKey = ch.IdentityPubHex()
		sess.IdentityMismatch = false
		sess.IdentityMismatchReason = ""
		_ = a.saveBrc100Session(sess)
	}
}

func (a *App) resolveDisplayHandle(pub, nodeNet string, mismatch bool) (*string, *string) {
	if mismatch {
		return nil, nil
	}
	if a.disc != nil {
		if rec, ok := a.disc.LocalClaimedHandle(); ok && strings.TrimSpace(rec.Acct) != "" {
			h := rec.Acct
			var bfDomain *string
			if d := strings.TrimSpace(rec.Domain); d != "" {
				bfDomain = &d
			}
			return &h, bfDomain
		}
	}
	if pub == "" {
		return nil, nil
	}
	dom := "nektar.run"
	if nodeNet == "testnet" {
		dom = "testnet.nektar.run"
	}
	if _, acct := discovery.DeriveKeyIdentityHandle(pub, dom); acct != "" {
		h := acct
		d := dom
		return &h, &d
	}
	return nil, nil
}

func (a *App) buildBrc100WalletState(balSpendable, balConfirmed uint64) Brc100WalletState {
	ch := a.mem.Chain()
	nodeNet := normalizeBrcNet(ch.Network())
	mode := ch.WalletMode()
	sess := a.loadBrc100Session()
	pinned := ch.IsIdentityPinned()
	var pinnedPubPtr *string
	if pp := strings.TrimSpace(ch.PinnedIdentityPub()); pp != "" {
		pinnedPubPtr = &pp
	}

	endpoint := firstNonEmpty(sess.Endpoint, nwallet.DefaultDesktopWireURL)
	custodyMode := "embedded"
	defaultProv := "Embedded BRC-100"
	if mode == "client" || pinned {
		custodyMode = "brc100-readonly"
		defaultProv = "BSV Desktop"
	}
	if sess.Disconnected {
		return Brc100WalletState{
			CustodyMode:       custodyMode,
			Connected:         false,
			Provider:          nil,
			Endpoint:          endpoint,
			IdentityPubKey:    nil,
			WalletNetwork:     nil,
			NetworkMatched:    false,
			ReadOnlySats:      0,
			ConfirmedSats:     0,
			IdentityPinned:    pinned,
			PinnedIdentityPub: pinnedPubPtr,
		}
	}

	prov := firstNonEmpty(sess.Provider, defaultProv)
	pub := firstNonEmpty(sess.IdentityPubKey, ch.IdentityPubHex())
	wNet := nodeNet
	if sess.DesktopProbed && sess.WalletNetwork != "" {
		wNet = normalizeBrcNet(sess.WalletNetwork)
	}
	matched := wNet == nodeNet
	mismatch, mismatchReason := a.checkPinnedDesktopIdentity(pub)
	if !mismatch && sess.IdentityMismatch {
		mismatch = true
		mismatchReason = sess.IdentityMismatchReason
	}
	var lastConn *int64
	if sess.LastConnectedAt > 0 {
		v := sess.LastConnectedAt
		lastConn = &v
	}
	bfHandle, bfDomain := a.resolveDisplayHandle(pub, nodeNet, mismatch)
	return Brc100WalletState{
		CustodyMode:            custodyMode,
		Connected:              true,
		Provider:               &prov,
		Endpoint:               endpoint,
		IdentityPubKey:         &pub,
		WalletNetwork:          &wNet,
		NetworkMatched:         matched,
		ReadOnlySats:           balSpendable,
		ConfirmedSats:          balConfirmed,
		LastConnectedAt:        lastConn,
		BfingerHandle:          bfHandle,
		BfingerDomain:          bfDomain,
		IdentityPinned:         pinned,
		PinnedIdentityPub:      pinnedPubPtr,
		IdentityMismatch:       mismatch,
		IdentityMismatchReason: mismatchReason,
	}
}

// checkBrc100SigningAllowed enforces active BRC-100 wallet connection, pinned identity match,
// and network match before executing spending or handle-claim actions.
func (a *App) checkBrc100SigningAllowed(ctx context.Context) (ok bool, code, reason string) {
	if a.mem == nil || a.mem.Chain() == nil {
		return false, "BRC100_DISCONNECTED", "wallet chain unavailable"
	}
	a.refreshDesktopBrc100Session(ctx, false)
	st := a.buildBrc100WalletState(0, 0)
	if !st.Connected {
		return false, "BRC100_DISCONNECTED", "BRC-100 Wallet required to sign — connect to approve transactions."
	}
	if st.IdentityMismatch {
		return false, "BRC100_IDENTITY_MISMATCH", firstNonEmpty(st.IdentityMismatchReason, "BSV Desktop identity key mismatch — switch wallet profile to sign.")
	}
	if !st.NetworkMatched {
		return false, "BRC100_NETWORK_MISMATCH", "BRC-100 network mismatch — switch wallet network to sign."
	}
	return true, "", ""
}

func (a *App) handleWalletBrc100Connect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
		Endpoint string `json:"endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil && err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	endpoint := strings.TrimSpace(in.Endpoint)
	if endpoint == "" {
		endpoint = nwallet.DefaultDesktopWireURL
	}
	if !isLoopbackEndpointURL(endpoint) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "BRC-100 endpoint must be loopback (127.0.0.1 / localhost)"})
		return
	}
	rawProvider := strings.TrimSpace(in.Provider)
	if rawProvider != "" && !strings.EqualFold(rawProvider, "BSV Desktop") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "only BSV Desktop is supported"})
		return
	}
	provider := "BSV Desktop"

	ch := a.mem.Chain()
	var probe nwallet.DesktopProbeStatus
	if (ch.Network() != "memory" && ch.Network() != "regtest") || !isDefaultDesktopWireEndpoint(in.Endpoint) {
		probe = nwallet.ProbeDesktopWallet(r.Context(), endpoint)
	}
	nowMs := time.Now().UnixMilli()
	var sess brc100SessionRecord

	switch {
	case probe.Available:
		if mismatch, reason := a.checkPinnedDesktopIdentity(probe.IdentityPub); mismatch {
			writeJSON(w, http.StatusConflict, map[string]any{
				"ok":               false,
				"code":             "BRC100_IDENTITY_MISMATCH",
				"identityMismatch": true,
				"error":            reason,
			})
			return
		}
		probeNet := normalizeBrcNet(probe.Network)
		nodeNet := normalizeBrcNet(ch.Network())
		resolvedEndpoint := firstNonEmpty(probe.WireURL, endpoint)
		attachedPub := firstNonEmpty(probe.IdentityPub, ch.IdentityPubHex())
		if probeNet == nodeNet && ch.Network() != "memory" && ch.Network() != "regtest" {
			pub, aErr := ch.AttachClientSigner(r.Context(), resolvedEndpoint)
			if aErr != nil {
				status := http.StatusBadRequest
				code := ""
				if errors.Is(aErr, chain.ErrIdentityKeyMismatch) {
					status = http.StatusConflict
					code = "BRC100_IDENTITY_MISMATCH"
				}
				writeJSON(w, status, map[string]any{"ok": false, "code": code, "error": aErr.Error()})
				return
			}
			if pub != "" {
				attachedPub = pub
			}
			a.hydrateDesktopHandleBestEffort(r.Context())
		}
		sess = brc100SessionRecord{
			Provider:        provider,
			Endpoint:        resolvedEndpoint,
			DesktopProbed:   true,
			WalletNetwork:   probeNet,
			IdentityPubKey:  attachedPub,
			Disconnected:    false,
			LastConnectedAt: nowMs,
		}
	case ch.WalletMode() == "client" || ch.IsIdentityPinned():
		msg := firstNonEmpty(probe.Error, fmt.Sprintf("%s not reachable at %s", provider, endpoint))
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "desktopRequired": true, "error": msg})
		return
	default:
		sess = brc100SessionRecord{
			Provider:        "Embedded BRC-100",
			Endpoint:        endpoint,
			DesktopProbed:   false,
			WalletNetwork:   normalizeBrcNet(ch.Network()),
			IdentityPubKey:  ch.IdentityPubHex(),
			Disconnected:    false,
			LastConnectedAt: nowMs,
		}
	}

	if err := a.saveBrc100Session(sess); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	bal, _ := ch.Balance(r.Context())
	brc := a.buildBrc100WalletState(bal.SpendableSats, bal.ConfirmedSats)
	a.BroadcastDashboardEvent("wallet_updated")
	a.BroadcastDashboardEvent("identity_updated")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "brc100": brc, "desktopAvailable": probe.Available})
}

func (a *App) handleWalletBrc100Disconnect(w http.ResponseWriter, _ *http.Request) {
	if a.mem != nil && a.mem.Chain() != nil {
		a.mem.Chain().DetachClientSigner()
	}
	sess := a.loadBrc100Session()
	sess.Disconnected = true
	if err := a.saveBrc100Session(sess); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	brc := a.buildBrc100WalletState(0, 0)
	a.BroadcastDashboardEvent("wallet_updated")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "brc100": brc})
}

// writeVerifyReceiptJSONWithAsOf enriches ReceiptVerification with evaluated trust report metadata.
func (a *App) writeVerifyReceiptJSONWithAsOf(w http.ResponseWriter, ver *memory.ReceiptVerification, asOfBlock int64) {
	if ver == nil {
		writeJSON(w, http.StatusOK, ver)
		return
	}
	raw, err := json.Marshal(ver)
	if err != nil {
		writeJSON(w, http.StatusOK, ver)
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		writeJSON(w, http.StatusOK, ver)
		return
	}
	if tr := a.buildReceiptTrustReport(ver, asOfBlock); tr != nil {
		payload["trustReport"] = tr
	}
	writeJSON(w, http.StatusOK, payload)
}
