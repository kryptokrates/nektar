package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/ilangpack"
)

const (
	envDecisionModelURL   = "NEKTAR_DECISION_URL"
	envDecisionModelKey   = "NEKTAR_DECISION_KEY"
	envDecisionModelName  = "NEKTAR_DECISION_MODEL"
	typeaheadDecisionWait = 400 * time.Millisecond
)

func (a *App) registerTypeaheadRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/ilang/typeahead", a.withAuth(http.HandlerFunc(a.handleILangTypeahead)))
}

// handleILangTypeahead runs the fast two-phase Rule Typeahead router locally by default
// (`RuleStandIn`) or optionally consults a user-configured Decision Model endpoint (`NEKTAR_DECISION_URL`)
// before deterministically compiling and validating candidate rules through mangle-go.
func (a *App) handleILangTypeahead(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var req ilangpack.TypeaheadRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if ext := a.queryOptionalDecisionModel(r.Context(), req); ext != nil {
		req.ExternalScores = ext
	}
	res := ilangpack.EvaluateRuleTypeahead(req)
	res.TotalElapsedMS = float64(time.Since(start).Microseconds()) / 1000.0
	writeJSON(w, http.StatusOK, res)
}

func (a *App) queryOptionalDecisionModel(ctx context.Context, req ilangpack.TypeaheadRequest) *ilangpack.TypeaheadModelScores {
	rawURL := strings.TrimSpace(os.Getenv(envDecisionModelURL))
	if rawURL == "" || strings.TrimSpace(req.Input) == "" {
		return nil
	}
	dCtx, cancel := context.WithTimeout(ctx, typeaheadDecisionWait)
	defer cancel()

	bodyBytes, err := json.Marshal(map[string]any{
		"input":          req.Input,
		"lockedTemplate": req.LockedTemplate,
		"model":          strings.TrimSpace(os.Getenv(envDecisionModelName)),
	})
	if err != nil {
		return nil
	}
	httpReq, err := http.NewRequestWithContext(dCtx, http.MethodPost, rawURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(os.Getenv(envDecisionModelKey)); key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	cli := sysutil.SafeHTTPClientForNetwork(appNetworkName(a.mem), typeaheadDecisionWait)
	resp, err := cli.Do(httpReq) //nolint:gosec // SSRF-guarded via sysutil.SafeHTTPClientForNetwork
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var out ilangpack.TypeaheadModelScores
	if json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(&out) != nil {
		return nil
	}
	if strings.TrimSpace(out.Backend) == "" {
		out.Backend = strings.TrimSpace(os.Getenv(envDecisionModelName))
	}
	return &out
}
