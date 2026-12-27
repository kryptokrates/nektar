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

	"github.com/kryptokrates/nektar-core/marketpolicy"
)

// MCPInput drives the unified `market` MCP & CLI contract.
type MCPInput struct {
	Action      string   `json:"action" jsonschema:"overview|policy|publish|retract|discover|buy|bounty|reclaim|history"`
	Space       string   `json:"space,omitempty" jsonschema:"Space name (e.g. personal or nektar)"`
	Seq         int64    `json:"seq,omitempty" jsonschema:"Exact fragment sequence number (space#seq)"`
	Seqs        []int64  `json:"seqs,omitempty" jsonschema:"Additional fragment sequence numbers"`
	ProductKind string   `json:"productKind,omitempty" jsonschema:"memory_packet|keyring_pass"`
	AccessLevel int      `json:"accessLevel,omitempty" jsonschema:"Access Level: 0 (Public), 25 (Context), 80 (Vault)"`
	Preset      string   `json:"preset,omitempty" jsonschema:"guardrail|open_creator|strict_buyer|free_zero_spend"`
	RawPolicy   string   `json:"rawPolicy,omitempty" jsonschema:"Portable .policy.json payload for import"`
	Title       string   `json:"title,omitempty" jsonschema:"Listing title"`
	Domains     []string `json:"domains,omitempty" jsonschema:"1..3 domain tags"`
	PriceSats   uint64   `json:"priceSats,omitempty" jsonschema:"Price in satoshis (0 for free public drop)"`
	MinEpoch    uint64   `json:"minEpoch,omitempty" jsonschema:"KeyRing start epoch"`
	MaxEpoch    uint64   `json:"maxEpoch,omitempty" jsonschema:"KeyRing end epoch"`
	Hubs        []string `json:"hubs,omitempty" jsonschema:"Target 1bsv Overlay Hub URLs"`
	OfferID     string   `json:"offerId,omitempty" jsonschema:"Listing OfferID"`
	WantID      string   `json:"wantId,omitempty" jsonschema:"Bounty WantID"`
	ID          string   `json:"id,omitempty" jsonschema:"Target ID for reclaim"`
	Op          string   `json:"op,omitempty" jsonschema:"Sub-operation (post or fulfill) for bounty"`
	Query       string   `json:"query,omitempty" jsonschema:"Search query or Wanted bounty prompt"`
	TargetSpace string   `json:"targetSpace,omitempty" jsonschema:"Destination Space when buying/adopting"`
	Direction   string   `json:"direction,omitempty" jsonschema:"Filter direction (all, in, out, self) for history"`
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
	case "policy":
		return e.execPolicyMCP(ctx, in, isAgent)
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
		return nil, fmt.Errorf("market: unknown action %q (want overview|policy|publish|retract|discover|buy|bounty|reclaim|history)", in.Action)
	}
}

func (e *Engine) execPolicyMCP(ctx context.Context, in MCPInput, isAgent bool) (any, error) {
	op := strings.ToLower(strings.TrimSpace(in.Op))
	actor := "human"
	if isAgent {
		actor = "agent"
	}
	switch op {
	case "", "show", "get", "export":
		env, err := e.GetPolicyEnvelope(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "envelope": env, "presets": marketpolicy.ListPresets()}, nil
	case "preset":
		if isAgent {
			return nil, errors.New("policy_admin_forbidden: autonomous AI agents cannot modify Market Policy")
		}
		env, err := e.ApplyPreset(ctx, firstNonEmpty(in.Preset, in.Query))
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "envelope": env}, nil
	case "import":
		if isAgent {
			return nil, errors.New("policy_admin_forbidden: autonomous AI agents cannot import Market Policy")
		}
		env, err := e.ImportPolicyJSON(ctx, []byte(in.RawPolicy))
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "envelope": env}, nil
	case "evaluate", "check":
		out := e.EvaluateAction(ctx, marketpolicy.ActionRequest{
			Actor:          actor,
			Action:         firstNonEmpty(in.Query, "buy"),
			Space:          in.Space,
			Domains:        in.Domains,
			AccessLevel:    in.AccessLevel,
			TeaserTitle:    in.Title,
			PriceSats:      in.PriceSats,
			OriginVerified: true,
			HubURLs:        in.Hubs,
		})
		return map[string]any{"ok": true, "outcome": out}, nil
	default:
		return nil, fmt.Errorf("market policy: unknown op %q (want show|preset|export|import|check)", in.Op)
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

// CallerInfoFunc extracts caller agent status, operator status, and verified BRC-104 pubkey from request context.
type CallerInfoFunc func(ctx context.Context) (isAgent, isOperator bool, callerPubHex string)

// RegisterRoutes mounts `/v1/market/*` HTTP handlers onto mux using the server's auth middlewares.
func RegisterRoutes(
	mux *http.ServeMux,
	getEngine func() *Engine,
	callerInfo CallerInfoFunc,
	withAuth func(http.Handler) http.Handler,
	withOpAuth func(http.Handler) http.Handler,
	withCapAuth func(http.Handler) http.Handler,
) {
	isAgent := func(ctx context.Context) bool {
		if callerInfo == nil {
			return false
		}
		a, _, _ := callerInfo(ctx)
		return a
	}
	isOperator := func(ctx context.Context) bool {
		if callerInfo == nil {
			return true
		}
		_, op, _ := callerInfo(ctx)
		return op
	}
	callerPub := func(ctx context.Context) string {
		if callerInfo == nil {
			return ""
		}
		_, _, pub := callerInfo(ctx)
		return pub
	}
	if withCapAuth == nil {
		withCapAuth = withAuth
	}
	mux.Handle("GET /v1/market/overview", withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ov, err := getEngine().Overview(r.Context(), strings.TrimSpace(r.URL.Query().Get("space")))
		writeMarketResp(w, ov, err)
	})))
	mux.Handle("GET /v1/market/policy", withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		env, err := getEngine().GetPolicyEnvelope(r.Context())
		if err != nil {
			writeMarketErr(w, http.StatusInternalServerError, err)
			return
		}
		writeMarketJSON(w, http.StatusOK, map[string]any{"ok": true, "envelope": env, "presets": marketpolicy.ListPresets()})
	})))
	mux.Handle("POST /v1/market/policy", withOpAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(r.Header.Get("X-Nektar-MCP-Client")) != "" || isAgent(r.Context()) {
			writeMarketErr(w, http.StatusForbidden, errors.New("policy_admin_forbidden: autonomous AI agents cannot modify Market Policy"))
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
		if err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		var req struct {
			Preset string                     `json:"preset"`
			Policy *marketpolicy.MarketPolicy `json:"policy"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		var env *marketpolicy.SignedMarketPolicyEnvelope
		switch {
		case req.Policy != nil:
			env, err = getEngine().SavePolicy(r.Context(), *req.Policy)
		case strings.TrimSpace(req.Preset) != "":
			env, err = getEngine().ApplyPreset(r.Context(), req.Preset)
		default:
			var direct marketpolicy.MarketPolicy
			if jErr := json.Unmarshal(raw, &direct); jErr != nil {
				writeMarketErr(w, http.StatusBadRequest, jErr)
				return
			}
			env, err = getEngine().SavePolicy(r.Context(), direct)
		}
		if err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		writeMarketJSON(w, http.StatusOK, map[string]any{"ok": true, "envelope": env, "presets": marketpolicy.ListPresets()})
	})))
	mux.Handle("POST /v1/market/policy/evaluate", withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req marketpolicy.ActionRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		if isAgent(r.Context()) || strings.TrimSpace(r.Header.Get("X-Nektar-MCP-Client")) != "" {
			req.Actor = "agent"
		} else if strings.TrimSpace(req.Actor) == "" {
			req.Actor = "human"
		}
		out := getEngine().EvaluateAction(r.Context(), req)
		writeMarketJSON(w, http.StatusOK, map[string]any{"ok": true, "outcome": out})
	})))
	mux.Handle("GET /v1/market/policy/export", withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		raw, env, err := getEngine().ExportPolicyJSON(r.Context())
		if err != nil {
			writeMarketErr(w, http.StatusInternalServerError, err)
			return
		}
		writeMarketJSON(w, http.StatusOK, map[string]any{"ok": true, "filename": "nektar-market.policy.json", "raw": string(raw), "envelope": env})
	})))
	mux.Handle("POST /v1/market/policy/import", withOpAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(r.Header.Get("X-Nektar-MCP-Client")) != "" || isAgent(r.Context()) {
			writeMarketErr(w, http.StatusForbidden, errors.New("policy_admin_forbidden: autonomous AI agents cannot import Market Policy"))
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
		if err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		var wrapped struct {
			Raw string `json:"raw"`
		}
		payload := raw
		if json.Unmarshal(raw, &wrapped) == nil && strings.TrimSpace(wrapped.Raw) != "" {
			payload = []byte(wrapped.Raw)
		}
		env, err := getEngine().ImportPolicyJSON(r.Context(), payload)
		if err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		writeMarketJSON(w, http.StatusOK, map[string]any{"ok": true, "envelope": env, "presets": marketpolicy.ListPresets()})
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
		in.CallerIsOperator = isOperator(r.Context()) && !in.IsAgentCaller
		in.callerAuthKnown = true
		if !in.CallerIsOperator && (in.OwnerVaultConfirmed || in.HumanOverrideConfirmed || in.AccessLevel >= 80) {
			writeMarketErr(w, http.StatusForbidden, errors.New("market_operator_required: Vault release and human policy overrides require operator authentication"))
			return
		}
		res, err := getEngine().Publish(r.Context(), in)
		if err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		writeMarketJSON(w, http.StatusOK, map[string]any{"ok": true, "listing": res})
	})))
	mux.Handle("POST /v1/market/fulfill", withCapAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req FulfillRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
			writeMarketErr(w, http.StatusBadRequest, err)
			return
		}
		if req.Payment == nil {
			if rawHdr := strings.TrimSpace(r.Header.Get("X-BSV-Payment")); rawHdr != "" {
				var pay MarketBRC29Payment
				if err := json.Unmarshal([]byte(rawHdr), &pay); err != nil {
					writeMarketErr(w, http.StatusPaymentRequired, fmt.Errorf("malformed X-BSV-Payment header: %w", err))
					return
				}
				req.Payment = &pay
			}
		}
		res, code, err := getEngine().FulfillOrder(r.Context(), req, callerPub(r.Context()))
		if err != nil {
			writeMarketErr(w, code, err)
			return
		}
		writeMarketJSON(w, http.StatusOK, res)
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
		in.CallerIsOperator = isOperator(r.Context()) && !in.IsAgentCaller
		in.callerAuthKnown = true
		if !in.CallerIsOperator && in.HumanOverrideConfirmed {
			writeMarketErr(w, http.StatusForbidden, errors.New("market_operator_required: human policy override requires operator authentication"))
			return
		}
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
		if (in.IsAgentCaller || !isOperator(r.Context())) && in.HumanOverrideConfirmed {
			writeMarketErr(w, http.StatusForbidden, errors.New("market_operator_required: human policy override requires operator authentication"))
			return
		}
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
