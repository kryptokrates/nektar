package marketsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// MCPInput drives the unified `market` MCP & CLI contract.
type MCPInput struct {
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

// ExecMCP dispatches all `market` actions for MCP, REST `/v1/tools/market`, and CLI.
func (e *Engine) ExecMCP(ctx context.Context, in MCPInput, isAgent bool) (any, error) {
	if e == nil {
		return nil, errors.New("market engine unavailable")
	}
	act := strings.ToLower(strings.TrimSpace(in.Action))
	switch act {
	case "", "overview", "list":
		return e.Overview(ctx, in.Space)
	case "discover":
		return e.execDiscover(ctx, in)
	case "publish":
		return e.Publish(ctx, PublishInput{
			Space: in.Space, Seq: in.Seq, Seqs: in.Seqs, ProductKind: in.ProductKind,
			Title: in.Title, Domains: in.Domains, PriceSats: in.PriceSats,
			MinEpoch: in.MinEpoch, MaxEpoch: in.MaxEpoch, Hubs: in.Hubs,
			DryRun: in.DryRun, IsAgentCaller: isAgent,
		})
	case "retract":
		return e.Retract(ctx, firstNonEmpty(in.OfferID, in.ID))
	case "buy":
		return e.Buy(ctx, BuyInput{
			OfferID: firstNonEmpty(in.OfferID, in.ID), TargetSpace: in.TargetSpace,
			MaxPriceSats: in.PriceSats, IsAgentCaller: isAgent,
		})
	case "bounty":
		return e.Bounty(ctx, BountyInput{
			Op: in.Op, WantID: firstNonEmpty(in.WantID, in.ID), Query: in.Query,
			Domains: in.Domains, Sats: in.PriceSats, Space: in.Space, Seq: in.Seq,
			IsAgentCaller: isAgent,
		})
	case "reclaim":
		return e.Reclaim(ctx, ReclaimInput{ID: firstNonEmpty(in.ID, in.WantID, in.OfferID)})
	case "history":
		entries := e.History(HistoryFilter{Direction: in.Direction, Space: in.Space, Limit: in.Limit})
		return map[string]any{"ok": true, "count": len(entries), "history": entries}, nil
	default:
		return nil, fmt.Errorf("market: unknown action %q (want overview|publish|retract|discover|buy|bounty|reclaim|history)", in.Action)
	}
}

func (e *Engine) execDiscover(ctx context.Context, in MCPInput) (any, error) {
	ov, err := e.Overview(ctx, in.Space)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(in.Query))
	if q == "" {
		return map[string]any{"ok": true, "discover": ov.Discover, "bounties": ov.Bounties, "hubHealth": ov.HubHealth}, nil
	}
	var offers []MarketListingRecord
	for _, r := range ov.Discover {
		if strings.Contains(strings.ToLower(r.Title+" "+r.Space+" "+strings.Join(r.Domains, " ")), q) {
			offers = append(offers, r)
		}
	}
	var bounties []MarketBountyRecord
	for _, b := range ov.Bounties {
		if strings.Contains(strings.ToLower(b.Query+" "+strings.Join(b.Domains, " ")), q) {
			bounties = append(bounties, b)
		}
	}
	return map[string]any{"ok": true, "discover": offers, "bounties": bounties, "hubHealth": ov.HubHealth}, nil
}

// RegisterRoutes mounts `/v1/market/*` HTTP handlers onto mux using the server's auth middlewares.
func RegisterRoutes(
	mux *http.ServeMux,
	getEngine func() *Engine,
	isAgent func(context.Context) bool,
	withAuth func(http.Handler) http.Handler,
	withOpAuth func(http.Handler) http.Handler,
) {
	mux.Handle("GET /v1/market/overview", withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ov, err := getEngine().Overview(r.Context(), strings.TrimSpace(r.URL.Query().Get("space")))
		writeMarketResp(w, ov, err)
	})))
	mux.Handle("GET /v1/market/discover", withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		out, err := getEngine().ExecMCP(r.Context(), MCPInput{
			Action: "discover",
			Space:  strings.TrimSpace(r.URL.Query().Get("space")),
			Query:  strings.TrimSpace(r.URL.Query().Get("q")),
		}, isAgent(r.Context()))
		writeMarketResp(w, out, err)
	})))
	mux.Handle("POST /v1/market/publish", withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in PublishInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in); err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		in.IsAgentCaller = isAgent(r.Context()) || strings.TrimSpace(r.Header.Get("X-Nektar-MCP-Client")) != ""
		res, err := getEngine().Publish(r.Context(), in)
		if err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		writeMarketJSON(w, http.StatusOK, map[string]any{"ok": true, "listing": res})
	})))
	mux.Handle("POST /v1/market/retract", withOpAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OfferID string `json:"offerId"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		res, err := getEngine().Retract(r.Context(), req.OfferID)
		if err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		writeMarketJSON(w, http.StatusOK, map[string]any{"ok": true, "listing": res})
	})))
	mux.Handle("POST /v1/market/buy", withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in BuyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		in.IsAgentCaller = isAgent(r.Context()) || strings.TrimSpace(r.Header.Get("X-Nektar-MCP-Client")) != ""
		res, err := getEngine().Buy(r.Context(), in)
		writeMarketResp(w, res, err)
	})))
	mux.Handle("POST /v1/market/bounty", withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in BountyInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		in.IsAgentCaller = isAgent(r.Context()) || strings.TrimSpace(r.Header.Get("X-Nektar-MCP-Client")) != ""
		res, err := getEngine().Bounty(r.Context(), in)
		if err != nil {
			writeMarketResp(w, nil, err)
			return
		}
		writeMarketJSON(w, http.StatusOK, map[string]any{"ok": true, "bounty": res})
	})))
	mux.Handle("POST /v1/market/reclaim", withOpAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in ReclaimInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		res, err := getEngine().Reclaim(r.Context(), in)
		writeMarketResp(w, res, err)
	})))
	mux.Handle("GET /v1/market/history", withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		q := r.URL.Query()
		limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
		entries := getEngine().History(HistoryFilter{
			Direction: strings.TrimSpace(q.Get("direction")), Space: strings.TrimSpace(q.Get("space")),
			FragmentRef: strings.TrimSpace(q.Get("fragment")), HubURL: strings.TrimSpace(q.Get("hub")),
			Handle: strings.TrimSpace(q.Get("handle")), Limit: limit,
		})
		if strings.EqualFold(strings.TrimSpace(q.Get("format")), "csv") {
			writeMarketJSON(w, http.StatusOK, map[string]any{"ok": true, "format": "csv", "raw": ExportHistoryCSV(entries), "count": len(entries)})
			return
		}
		writeMarketJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(entries), "history": entries})
	})))
}

func writeMarketResp(w http.ResponseWriter, out any, err error) {
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrSpendGuardApprovalRequired) {
			code = http.StatusAccepted
		}
		writeMarketErr(w, code, err)
		return
	}
	writeMarketJSON(w, http.StatusOK, out)
}

func writeMarketJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeMarketErr(w http.ResponseWriter, code int, err error) {
	writeMarketJSON(w, code, map[string]any{"ok": false, "error": err.Error()})
}
