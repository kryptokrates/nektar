package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/server/marketsvc"
)

// MCPMarketInput drives the unified `market` operator MCP tool (replacing legacy BRC-105 `store`).
type MCPMarketInput struct {
	Action      string   `json:"action" jsonschema:"overview|publish|retract|discover|buy|bounty|reclaim|history"`
	Space       string   `json:"space,omitempty" jsonschema:"Space name (e.g. personal or nektar)"`
	Seq         int64    `json:"seq,omitempty" jsonschema:"Exact fragment sequence number (space#seq)"`
	Seqs        []int64  `json:"seqs,omitempty" jsonschema:"Additional fragment sequence numbers"`
	ProductKind string   `json:"productKind,omitempty" jsonschema:"memory_packet|keyring_pass"`
	Title       string   `json:"title,omitempty" jsonschema:"Listing title"`
	Domains     []string `json:"domains,omitempty" jsonschema:"1..3 domain tags"`
	PriceSats   uint64   `json:"priceSats,omitempty" jsonschema:"Price in satoshis (0 for free public drop)"`
	MinEpoch    uint64   `json:"minEpoch,omitempty" jsonschema:"KeyRing start epoch"`
	MaxEpoch    uint64   `json:"maxEpoch,omitempty" jsonschema:"KeyRing end epoch"`
	Hubs        []string `json:"hubs,omitempty" jsonschema:"Target 1bsv Overlay Hub URLs"`
	OfferID     string   `json:"offerId,omitempty" jsonschema:"Listing OfferID"`
	WantID      string   `json:"wantId,omitempty" jsonschema:"Bounty WantID"`
	ID          string   `json:"id,omitempty" jsonschema:"Target ID for reclaim"`
	Op          string   `json:"op,omitempty" jsonschema:"post|fulfill for action=bounty"`
	Query       string   `json:"query,omitempty" jsonschema:"Search query or Wanted bounty prompt"`
	TargetSpace string   `json:"targetSpace,omitempty" jsonschema:"Destination Space when buying/adopting"`
	Direction   string   `json:"direction,omitempty" jsonschema:"all|in|out|self for action=history"`
	Limit       int      `json:"limit,omitempty" jsonschema:"Row limit"`
	DryRun      bool     `json:"dryRun,omitempty" jsonschema:"Preview Shared vs KeptPrivate without publishing"`
}

func (tb *Toolbox) marketEngine() *marketsvc.Engine {
	if tb == nil {
		return nil
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if tb.market == nil {
		tb.market = marketsvc.New(tb.mem, tb.disc, tb.httpClient, tb.dataDir)
	}
	return tb.market
}

func (tb *Toolbox) isAgentCaller(ctx context.Context) bool {
	cc := CallerContextFor(ctx, policy.Principal{})
	if cc.FromHTTP && cc.IsOperator {
		return false
	}
	lbl := strings.ToLower(strings.TrimSpace(CallerLabelFromContext(ctx)))
	return lbl != "" && lbl != "cli" && lbl != "operator"
}

// ExecMarketMCP executes `market` actions identically across MCP, `/v1/tools/market`, and CLI.
func (tb *Toolbox) ExecMarketMCP(ctx context.Context, in MCPMarketInput) (any, error) {
	eng := tb.marketEngine()
	if eng == nil {
		return nil, errors.New("market engine unavailable")
	}
	act := strings.ToLower(strings.TrimSpace(in.Action))
	isAgent := tb.isAgentCaller(ctx)
	switch act {
	case "", "overview", "list":
		return eng.Overview(ctx, in.Space)
	case "discover":
		ov, err := eng.Overview(ctx, in.Space)
		if err != nil {
			return nil, err
		}
		q := strings.ToLower(strings.TrimSpace(in.Query))
		if q == "" {
			return map[string]any{"ok": true, "discover": ov.Discover, "bounties": ov.Bounties, "hubHealth": ov.HubHealth}, nil
		}
		var offers []marketsvc.MarketListingRecord
		for _, r := range ov.Discover {
			if strings.Contains(strings.ToLower(r.Title+" "+r.Space+" "+strings.Join(r.Domains, " ")), q) {
				offers = append(offers, r)
			}
		}
		var bounties []marketsvc.MarketBountyRecord
		for _, b := range ov.Bounties {
			if strings.Contains(strings.ToLower(b.Query+" "+strings.Join(b.Domains, " ")), q) {
				bounties = append(bounties, b)
			}
		}
		return map[string]any{"ok": true, "discover": offers, "bounties": bounties, "hubHealth": ov.HubHealth}, nil
	case "publish":
		return eng.Publish(ctx, marketsvc.PublishInput{
			Space:         in.Space,
			Seq:           in.Seq,
			Seqs:          in.Seqs,
			ProductKind:   in.ProductKind,
			Title:         in.Title,
			Domains:       in.Domains,
			PriceSats:     in.PriceSats,
			MinEpoch:      in.MinEpoch,
			MaxEpoch:      in.MaxEpoch,
			Hubs:          in.Hubs,
			DryRun:        in.DryRun,
			IsAgentCaller: isAgent,
		})
	case "retract":
		return eng.Retract(ctx, firstNonEmpty(in.OfferID, in.ID))
	case "buy":
		return eng.Buy(ctx, marketsvc.BuyInput{
			OfferID:       firstNonEmpty(in.OfferID, in.ID),
			TargetSpace:   in.TargetSpace,
			MaxPriceSats:  in.PriceSats,
			IsAgentCaller: isAgent,
		})
	case "bounty":
		return eng.Bounty(ctx, marketsvc.BountyInput{
			Op:            in.Op,
			WantID:        firstNonEmpty(in.WantID, in.ID),
			Query:         in.Query,
			Domains:       in.Domains,
			Sats:          in.PriceSats,
			Space:         in.Space,
			Seq:           in.Seq,
			IsAgentCaller: isAgent,
		})
	case "reclaim":
		return eng.Reclaim(ctx, marketsvc.ReclaimInput{ID: firstNonEmpty(in.ID, in.WantID, in.OfferID)})
	case "history":
		entries := eng.History(marketsvc.HistoryFilter{
			Direction: in.Direction,
			Space:     in.Space,
			Limit:     in.Limit,
		})
		return map[string]any{"ok": true, "count": len(entries), "history": entries}, nil
	default:
		return nil, fmt.Errorf("market: unknown action %q (want overview|publish|retract|discover|buy|bounty|reclaim|history)", in.Action)
	}
}

func (a *App) registerMarketRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/market/overview", a.withAuth(http.HandlerFunc(a.handleMarketOverview)))
	mux.Handle("GET /v1/market/discover", a.withAuth(http.HandlerFunc(a.handleMarketDiscover)))
	mux.Handle("POST /v1/market/publish", a.withAuth(http.HandlerFunc(a.handleMarketPublish)))
	mux.Handle("POST /v1/market/retract", a.withOperatorAuth(http.HandlerFunc(a.handleMarketRetract)))
	mux.Handle("POST /v1/market/buy", a.withAuth(http.HandlerFunc(a.handleMarketBuy)))
	mux.Handle("POST /v1/market/bounty", a.withAuth(http.HandlerFunc(a.handleMarketBounty)))
	mux.Handle("POST /v1/market/reclaim", a.withOperatorAuth(http.HandlerFunc(a.handleMarketReclaim)))
	mux.Handle("GET /v1/market/history", a.withAuth(http.HandlerFunc(a.handleMarketHistory)))
}

func (a *App) handleMarketOverview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ov, err := a.toolbox.marketEngine().Overview(r.Context(), strings.TrimSpace(r.URL.Query().Get("space")))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (a *App) handleMarketDiscover(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	out, err := a.toolbox.ExecMarketMCP(r.Context(), MCPMarketInput{
		Action: "discover",
		Space:  strings.TrimSpace(r.URL.Query().Get("space")),
		Query:  strings.TrimSpace(r.URL.Query().Get("q")),
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleMarketPublish(w http.ResponseWriter, r *http.Request) {
	var in marketsvc.PublishInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	in.IsAgentCaller = a.toolbox.isAgentCaller(r.Context())
	res, err := a.toolbox.marketEngine().Publish(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "listing": res})
}

func (a *App) handleMarketRetract(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OfferID string `json:"offerId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := a.toolbox.marketEngine().Retract(r.Context(), req.OfferID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "listing": res})
}

func (a *App) handleMarketBuy(w http.ResponseWriter, r *http.Request) {
	var in marketsvc.BuyInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	in.IsAgentCaller = a.toolbox.isAgentCaller(r.Context())
	res, err := a.toolbox.marketEngine().Buy(r.Context(), in)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, marketsvc.ErrSpendGuardApprovalRequired) {
			code = http.StatusAccepted
		}
		writeErr(w, code, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleMarketBounty(w http.ResponseWriter, r *http.Request) {
	var in marketsvc.BountyInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	in.IsAgentCaller = a.toolbox.isAgentCaller(r.Context())
	res, err := a.toolbox.marketEngine().Bounty(r.Context(), in)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, marketsvc.ErrSpendGuardApprovalRequired) {
			code = http.StatusAccepted
		}
		writeErr(w, code, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "bounty": res})
}

func (a *App) handleMarketReclaim(w http.ResponseWriter, r *http.Request) {
	var in marketsvc.ReclaimInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := a.toolbox.marketEngine().Reclaim(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleMarketHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
	entries := a.toolbox.marketEngine().History(marketsvc.HistoryFilter{
		Direction:   strings.TrimSpace(q.Get("direction")),
		Space:       strings.TrimSpace(q.Get("space")),
		FragmentRef: strings.TrimSpace(q.Get("fragment")),
		HubURL:      strings.TrimSpace(q.Get("hub")),
		Handle:      strings.TrimSpace(q.Get("handle")),
		Limit:       limit,
	})
	if strings.EqualFold(strings.TrimSpace(q.Get("format")), "csv") {
		csvText := marketsvc.ExportHistoryCSV(entries)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "format": "csv", "raw": csvText, "count": len(entries)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(entries), "history": entries})
}
