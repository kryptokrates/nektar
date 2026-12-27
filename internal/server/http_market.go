package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/server/marketsvc"
)

// MCPMarketInput aliases `marketsvc.MCPInput` for MCP tool registration.
type MCPMarketInput = marketsvc.MCPInput

func (tb *Toolbox) marketEngine() *marketsvc.Engine {
	if tb == nil {
		return nil
	}
	tb.mu.RLock()
	eng := tb.market
	tb.mu.RUnlock()
	if eng != nil {
		return eng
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

// ExecMarketMCP delegates `market` tool execution to `marketsvc.Engine`.
func (tb *Toolbox) ExecMarketMCP(ctx context.Context, in MCPMarketInput) (any, error) {
	return tb.marketEngine().ExecMCP(ctx, in, tb.isAgentCaller(ctx))
}

func (a *App) marketCallerInfo(ctx context.Context) (isAgent, isOp bool, pubHex string) {
	auth, has := CallerAuthFromContext(ctx)
	return a.toolbox.isAgentCaller(ctx), !has || auth.IsOperator, auth.CallerPubHex
}

func (a *App) registerMarketRoutes(mux *http.ServeMux) {
	if eng := a.toolbox.marketEngine(); eng != nil && strings.TrimSpace(a.cfg.PublicURL) != "" {
		eng.SetSellerEndpoint(a.cfg.PublicURL)
	}
	marketsvc.RegisterRoutes(mux, a.toolbox.marketEngine, a.marketCallerInfo, a.withAuth, a.withOperatorAuth, a.withCapabilityAuth)
}
