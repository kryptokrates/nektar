package localapp

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func (b *bridgeServer) registerUXHostRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/host/skip-patterns", b.withSession(b.handleHostSkipPatterns))
	mux.HandleFunc("/api/host/defense-webhook", b.withSession(b.handleHostDefenseWebhook))
	mux.HandleFunc("/api/host/promote-public", b.withSession(b.handleHostPromotePublic))
	b.registerGlassWallHostRoutes(mux)
	mux.HandleFunc("/api/host/memory-events", b.withSessionQuery(b.handleHostMemoryEvents))
	mux.HandleFunc("/api/host/judge-events", b.withSessionQuery(b.handleHostJudgeEvents))
	mux.HandleFunc("/api/host/gate-events", b.withSessionQuery(b.handleHostGateEvents))
}

// handleVerifyUX verifies nektarr1.* tokens or in-memory drag-and-drop (.proof.html, .receipt.json, .zip) payloads
// without prompting the user for local filesystem paths.
func (b *bridgeServer) handleVerifyUX(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Input         string `json:"input"`
		Filename      string `json:"filename,omitempty"`
		PayloadBase64 string `json:"payloadBase64,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 20<<20)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	var rawBytes []byte
	if b64 := strings.TrimSpace(req.PayloadBase64); b64 != "" {
		decoded, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			writeBridgeErr(w, http.StatusBadRequest, errors.New("invalid base64 proof payload"))
			return
		}
		if len(decoded) > 16<<20 {
			writeBridgeErr(w, http.StatusRequestEntityTooLarge, errors.New("proof payload exceeds 16 MiB cap"))
			return
		}
		rawBytes = decoded
	}
	if b.cfg.VerifyPayload != nil && (len(rawBytes) > 0 || strings.TrimSpace(req.Input) != "") {
		out, err := b.cfg.VerifyPayload(r.Context(), strings.TrimSpace(req.Filename), rawBytes, strings.TrimSpace(req.Input))
		if err != nil {
			writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": false, "verdict": "red", "detail": err.Error()})
			return
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "verdict": "green", "detail": out})
		return
	}
	b.handleVerifyFallback(w, r, strings.TrimSpace(req.Input))
}

func (b *bridgeServer) handleVerifyFallback(w http.ResponseWriter, r *http.Request, input string) {
	if b.cfg.VerifyToken == nil {
		writeBridgeErr(w, http.StatusServiceUnavailable, errors.New("verify handler unavailable"))
		return
	}
	out, err := b.cfg.VerifyToken(r.Context(), input)
	if err != nil {
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": false, "verdict": "red", "detail": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "verdict": "green", "detail": out})
}

func (b *bridgeServer) handleHostSkipPatterns(w http.ResponseWriter, r *http.Request) {
	space := strings.TrimSpace(r.URL.Query().Get("space"))
	if space == "" {
		space = "personal"
	}
	ep := b.resolveEndpoints()
	b.proxyLoopback(w, r, ep.MemoryURL, ep.MemoryToken, "/v1/doors/"+url.PathEscape(space)+"/skip-rules", false)
}

func (b *bridgeServer) handleHostDefenseWebhook(w http.ResponseWriter, r *http.Request) {
	ep := b.resolveEndpoints()
	b.proxyLoopback(w, r, ep.MemoryURL, ep.MemoryToken, "/v1/defense/webhook", false)
}

func (b *bridgeServer) handleHostPromotePublic(w http.ResponseWriter, r *http.Request) {
	space := strings.TrimSpace(r.URL.Query().Get("space"))
	if space == "" {
		space = "personal"
	}
	ep := b.resolveEndpoints()
	b.proxyLoopback(w, r, ep.MemoryURL, ep.MemoryToken, "/v1/spaces/"+url.PathEscape(space)+"/promote-public", false)
}
