package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/verdictstore"
)

func (a *App) registerPoolRoutes(mux *http.ServeMux) {
	// Anti-Poisoning Community Markdown Quarantine Pool (>= 3 independent paying BSV wallets + Public-zone bans)
	mux.Handle("GET /v1/pool/submissions", a.withAuth(http.HandlerFunc(a.handleListCommunityPool)))
	mux.Handle("POST /v1/pool/submit", a.withBRC104Optional(http.HandlerFunc(a.handleSubmitCommunityPool)))
	mux.Handle("POST /v1/pool/endorse", a.withBRC104Optional(http.HandlerFunc(a.handleEndorseCommunityPool)))
	mux.Handle("POST /v1/pool/evaluate", a.withOperatorAuth(http.HandlerFunc(a.handleEvaluateCommunityPool)))
}

func (a *App) bridgePromotedCommunityNoteToMemory(ctx context.Context, sub verdictstore.CommunityPoolSubmission) error {
	if a == nil || a.mem == nil || a.mem.Chain() == nil {
		return nil
	}
	netName := strings.ToLower(strings.TrimSpace(a.mem.Chain().Network()))
	explicitURL := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL"))
	if explicitURL == "" && (netName == "" || netName == "memory" || netName == "regtest") {
		return nil
	}
	target, compTok := a.resolveCompanionMemoryTarget()
	if target == nil || !isLoopbackURL(target.String()) {
		return fmt.Errorf("community pool memory bridge refused non-loopback target")
	}
	payload, err := json.Marshal(map[string]any{
		"space": "community-pool",
		"path":  "memory/imports/community-pool/" + sub.ID + ".md",
		"level": 0,
		"text":  sub.Markdown,
		"tags":  []string{"community-pool", "promoted"},
	})
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, target.String()+"/v1/remember", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if compTok != "" {
		req.Header.Set("Authorization", "Bearer "+compTok)
	}
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("companion memory bridge HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (a *App) handleListCommunityPool(w http.ResponseWriter, _ *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	subs := a.verdictStore.ListCommunityNotes()
	writeJSON(w, http.StatusOK, map[string]any{"count": len(subs), "submissions": subs})
}

func (a *App) handleSubmitCommunityPool(w http.ResponseWriter, r *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	if !a.allowVerifyIP(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return
	}
	var in verdictstore.SubmitPoolNoteInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	sub, err := a.verdictStore.SubmitCommunityNote(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (a *App) handleEndorseCommunityPool(w http.ResponseWriter, r *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	if !a.allowVerifyIP(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return
	}
	var in verdictstore.EndorsePoolNoteInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	sub, err := a.verdictStore.EndorseCommunityNoteWithBSV(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (a *App) handleEvaluateCommunityPool(w http.ResponseWriter, r *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	var in struct {
		AgentID      string `json:"agentId"`
		SubmissionID string `json:"submissionId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := a.verdictStore.EvaluateAndPromoteCommunityNote(r.Context(), in.AgentID, in.SubmissionID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
