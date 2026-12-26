package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/verdictstore"
)

func (a *App) registerOfferMountRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/offers/mounts", a.withAuth(http.HandlerFunc(a.handleListOfferMounts)))
	mux.Handle("POST /v1/offers/mounts", a.withOperatorAuth(http.HandlerFunc(a.handleSaveOfferMount)))
	mux.Handle("DELETE /v1/offers/mounts", a.withOperatorAuth(http.HandlerFunc(a.handleDeleteOfferMount)))
	mux.Handle("POST /v1/offers/mounts/ask", a.withAuth(http.HandlerFunc(a.handleAskMountedOracle)))
}

func (a *App) handleListOfferMounts(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var mounts []judge.TrustedOfferMount
	if a != nil && a.mem != nil && a.mem.OfferStore() != nil {
		mounts = a.mem.OfferStore().ListMounts()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"count":  len(mounts),
		"mounts": mounts,
	})
}

func (a *App) handleSaveOfferMount(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil || a.mem.OfferStore() == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("offer store unavailable"))
		return
	}
	var in judge.TrustedOfferMount
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(in.HubURL) == "" {
		if targets := a.metricsHubTargets(); len(targets) > 0 {
			in.HubURL = targets[0]
		}
	}
	saved, err := a.mem.OfferStore().SaveMount(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mount": saved})
}

func (a *App) handleDeleteOfferMount(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil || a.mem.OfferStore() == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("offer store unavailable"))
		return
	}
	var req struct {
		HubURL  string `json:"hubUrl"`
		OfferID string `json:"offerId"`
	}
	if r.ContentLength != 0 {
		_ = json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req)
	}
	if req.HubURL == "" {
		req.HubURL = strings.TrimSpace(r.URL.Query().Get("hubUrl"))
	}
	if req.OfferID == "" {
		req.OfferID = strings.TrimSpace(r.URL.Query().Get("offerId"))
	}
	if req.HubURL == "" {
		if targets := a.metricsHubTargets(); len(targets) > 0 {
			req.HubURL = targets[0]
		}
	}
	if err := a.mem.OfferStore().DeleteMount(req.HubURL, req.OfferID); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "offerId": req.OfferID})
}

func (a *App) handleAskMountedOracle(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.toolbox == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("toolbox unavailable"))
		return
	}
	var req askMountedOracleReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := a.toolbox.execAskMountedOracle(r.Context(), req)
	if err != nil {
		code := http.StatusUnprocessableEntity
		switch {
		case errors.Is(err, judge.ErrOfferNotMounted):
			code = http.StatusForbidden
		case errors.Is(err, judge.ErrOfferPriceExceedsCap), errors.Is(err, judge.ErrOfferPayeeMismatch):
			code = http.StatusPaymentRequired
		}
		writeErr(w, code, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func recordOutgoingOfferPaymentDB(mem *judge.Service, res *judge.QueryPaidOfferResult) {
	if mem == nil || mem.DB() == nil || res == nil || res.PaidSats == 0 || res.IdempotentReplay {
		return
	}
	if err := mem.DB().RecordPayment(store.PaymentRecord{
		Direction: store.PaymentDirOut,
		Sats:      res.PaidSats,
		Space:     strings.TrimSpace(res.Shard),
		OfferID:   strings.TrimSpace(res.OfferID),
		TxID:      strings.TrimSpace(res.PaidTxID),
		Kind:      store.PaymentKindAnswer,
	}); err != nil {
		log.Printf("offers: record outgoing payment %s failed: %v", strings.TrimSpace(res.PaidTxID), err)
	}
}

type askMountedOracleReq struct {
	HubURL       string   `json:"hubUrl,omitempty"`
	OfferID      string   `json:"offerId"`
	Query        string   `json:"query,omitempty"`
	QueryAtom    string   `json:"queryAtom,omitempty"`
	QueryFacts   []string `json:"queryFacts,omitempty"`
	MaxPriceSats uint64   `json:"maxPriceSats,omitempty"`
}

func (tb *Toolbox) execAskMountedOracle(ctx context.Context, req askMountedOracleReq) (*judge.QueryPaidOfferResult, error) {
	if tb == nil || tb.mem == nil || tb.mem.OfferStore() == nil {
		return nil, errors.New("offer store unavailable")
	}
	mnt, ok := tb.mem.OfferStore().GetMount(req.HubURL, req.OfferID)
	if !ok || mnt == nil || !mnt.Enabled {
		return nil, judge.ErrOfferNotMounted
	}
	capSats := mnt.MaxPriceSats
	if req.MaxPriceSats > 0 && req.MaxPriceSats < capSats {
		capSats = req.MaxPriceSats
	}
	res, err := tb.mem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       mnt.HubURL,
		OfferID:      mnt.OfferID,
		QueryAtom:    strings.TrimSpace(req.QueryAtom),
		QueryFacts:   req.QueryFacts,
		PublicQuery:  strings.TrimSpace(req.Query),
		MaxPriceSats: capSats,
		PayUnbroadcast: func(pCtx context.Context, payeePubHex string, sats uint64, memo string) (string, func(context.Context) error, func(context.Context) error, error) {
			ub, uErr := verdictstore.BuildUnbroadcastBRC105PaymentWithMemo(pCtx, tb.mem.Chain(), payeePubHex, sats, memo)
			if uErr != nil {
				return "", nil, nil, uErr
			}
			return ub.Header, ub.Settle, ub.Abort, nil
		},
	})
	if err != nil {
		return nil, err
	}
	recordOutgoingOfferPaymentDB(tb.mem, res)
	if res.PaidSats > 0 && !res.IdempotentReplay {
		tb.mem.OfferStore().RecordMountSpend(mnt.HubURL, mnt.OfferID, res.PaidSats)
	}
	return res, nil
}

// recallPublicSpaceFromCompanion fetches strictly Level-0 Public Access Level Markdown snippets from the
// local loopback nektar-memory companion (:18422). Context & Vault Access Levels are unreachable.
func (a *App) recallPublicSpaceFromCompanion(ctx context.Context, space, query string) []judge.PublicMemorySnippet {
	sp := strings.TrimSpace(space)
	q := strings.TrimSpace(query)
	if a == nil || sp == "" || q == "" {
		return nil
	}
	netName := appNetworkName(a.mem)
	baseURL := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL"))
	if baseURL == "" {
		baseURL = "http://127.0.0.1:18422"
		if netName == "testnet" || netName == "test" {
			baseURL = "http://127.0.0.1:18432"
		}
	}
	if !sysutil.IsLoopbackEndpointURL(baseURL) {
		return nil
	}
	endpoint := strings.TrimRight(baseURL, "/") + "/v1/spaces/" + url.PathEscape(sp) + "/public-recall"
	payload, err := json.Marshal(map[string]any{"query": q, "limit": 5})
	if err != nil {
		return nil
	}
	rCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rCtx, http.MethodPost, endpoint, bytes.NewReader(payload)) //nolint:gosec // G704: strictly loopback companion URL verified by core.IsLoopbackEndpointURL
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := readCompanionMemoryTokenWithDataDir(netName, a.cfg.DataDir); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	hc := newBridgeHTTPClient(2 * time.Second)
	resp, err := hc.Do(req) //nolint:gosec // G704: strictly loopback companion URL verified above
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var out struct {
		Snippets []judge.PublicMemorySnippet `json:"snippets"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&out) != nil {
		return nil
	}
	return out.Snippets
}
