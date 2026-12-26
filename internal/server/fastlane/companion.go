package fastlane

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/authornlp"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
)

type RememberDraftSuggestion struct {
	Space string `json:"space"`
	Prose string `json:"prose"`
	Actor string `json:"actor,omitempty"`
}

type SyncRememberBatchRequest struct {
	Facts           *judge.AssertFactInput     `json:"facts,omitempty"`
	PolicyFacts     *judge.AssertFactInput     `json:"policyFacts,omitempty"`
	VerifiedILang   *judge.SyncSpaceILangInput `json:"verifiedILang,omitempty"`
	DraftSuggestion *RememberDraftSuggestion   `json:"draftSuggestion,omitempty"`
}

type BatchSyncDeps struct {
	Mem              *judge.Service
	AuthorNLP        *authornlp.Extractor
	CallerIsOperator bool
	CallerLabel      string
	BuildOverview    func(context.Context, string) []ilangpack.UnifiedRuleItem
}

func ServeSyncRememberBatch(w http.ResponseWriter, r *http.Request, d BatchSyncDeps) {
	var req SyncRememberBatchRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	resp := map[string]any{"ok": true, "batchSync": true}
	if req.Facts != nil && (len(req.Facts.Atoms) > 0 || len(req.Facts.Assertions) > 0) {
		res, err := d.Mem.AssertFact(r.Context(), *req.Facts)
		if err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		resp["factsResult"] = res
	}
	if req.PolicyFacts != nil && (len(req.PolicyFacts.Atoms) > 0 || len(req.PolicyFacts.Assertions) > 0) {
		res, err := d.Mem.AssertFact(r.Context(), *req.PolicyFacts)
		if err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		resp["policyFactsResult"] = res
	}
	if status, errPayload := applyBatchILangOrDraft(r, req, d, resp); status != 0 {
		writeJSON(w, status, errPayload)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func applyBatchILangOrDraft(r *http.Request, req SyncRememberBatchRequest, d BatchSyncDeps, resp map[string]any) (int, map[string]string) {
	if req.VerifiedILang != nil && strings.TrimSpace(req.VerifiedILang.RawMarkdown) != "" {
		res, err := d.Mem.SyncVerifiedSpaceILang(r.Context(), *req.VerifiedILang, d.CallerIsOperator)
		if err != nil {
			switch {
			case errors.Is(err, judge.ErrProvenanceSignatureRequired):
				return http.StatusForbidden, map[string]string{"error": err.Error(), "code": "ERR_PROVENANCE_SIGNATURE_REQUIRED"}
			case errors.Is(err, judge.ErrDoorOwnerKeyMismatch):
				return http.StatusForbidden, map[string]string{"error": err.Error(), "code": "ERR_DOOR_OWNER_MISMATCH"}
			default:
				return http.StatusUnprocessableEntity, map[string]string{"error": err.Error()}
			}
		}
		resp["ilangResult"] = res
		return 0, nil
	}
	if req.DraftSuggestion == nil || strings.TrimSpace(req.DraftSuggestion.Prose) == "" || d.AuthorNLP == nil {
		return 0, nil
	}
	sp := strings.TrimSpace(req.DraftSuggestion.Space)
	if sp == "" {
		sp = "personal"
	}
	taReq := ilangpack.TypeaheadRequest{
		Input: strings.TrimSpace(req.DraftSuggestion.Prose),
		Space: sp,
	}
	if d.BuildOverview != nil {
		taReq.AvailableRules = ilangpack.BuildSubRuleCandidates(d.BuildOverview(r.Context(), sp))
	}
	taRes := d.AuthorNLP.UpgradeTypeahead(r.Context(), taReq, ilangpack.EvaluateRuleTypeahead(taReq))
	if !taRes.OK || taRes.Status != "card" || taRes.Card == nil || !taRes.Card.ReadyToSave || strings.TrimSpace(taRes.Card.ILangSource) == "" {
		return 0, nil
	}
	draftShard := strings.TrimSpace(taRes.Card.Space)
	if draftShard == "" {
		draftShard = sp
	}
	actor := strings.TrimSpace(req.DraftSuggestion.Actor)
	if actor == "" {
		actor = d.CallerLabel
	}
	if draft, dErr := d.Mem.CreateRuleDraft(r.Context(), judge.CreateRuleDraftInput{
		Shard: draftShard, Space: sp, Scope: taRes.Card.Scope,
		Prose: taReq.Input, ILangSource: taRes.Card.ILangSource, DraftedBy: actor,
	}); dErr == nil && draft != nil {
		resp["draftCreated"] = true
		resp["draft"] = draft
	}
	return 0, nil
}

type CompanionProxyDeps struct {
	NoForwardHeader string
	IsLoopbackHost  func(string) bool
	IsLoopbackURL   func(string) bool
	ResolveTarget   func() (*url.URL, string)
}

func ServeCompanionProxy(w http.ResponseWriter, r *http.Request, d CompanionProxyDeps) {
	if !sysutil.IsStrictDirectLoopback(r) || (d.IsLoopbackHost != nil && !d.IsLoopbackHost(r.Host)) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "companion memory proxy is restricted to direct loopback callers", "code": "ERR_LOOPBACK_ONLY"})
		return
	}
	if strings.TrimSpace(r.Header.Get(d.NoForwardHeader)) == "1" {
		writeJSON(w, http.StatusLoopDetected, map[string]string{"error": "companion forwarding loop prevented", "code": "ERR_COMPANION_LOOP"})
		return
	}
	target, compTok := d.ResolveTarget()
	if target == nil || (d.IsLoopbackURL != nil && !d.IsLoopbackURL(target.String())) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "loopback nektar-memory companion is not configured", "code": "ERR_COMPANION_UNAVAILABLE"})
		return
	}
	subPath := strings.TrimPrefix(r.URL.Path, "/v1/memory")
	if subPath == "" || subPath == "/" {
		subPath = "/health"
	}
	if !strings.HasPrefix(subPath, "/") {
		subPath = "/" + subPath
	}
	upstreamPath := "/v1" + subPath
	if strings.HasPrefix(subPath, "/v1/") || subPath == "/v1" {
		upstreamPath = subPath
	}
	upstreamURL := strings.TrimRight(target.String(), "/") + upstreamPath
	if r.URL.RawQuery != "" {
		upstreamURL += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, upstreamURL, r.Body) //nolint:gosec // G704: loopback-verified companion target
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	for k, vals := range r.Header {
		switch strings.ToLower(k) {
		case "host", "authorization", "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade":
			continue
		}
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set(d.NoForwardHeader, "1")
	if req.Header.Get("X-Nektar-CSRF") == "" {
		req.Header.Set("X-Nektar-CSRF", "1")
	}
	if compTok != "" {
		req.Header.Set("Authorization", "Bearer "+compTok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req) // #nosec G704 -- loopback-verified companion target
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "nektar-memory companion unreachable on loopback: " + err.Error(), "code": "ERR_COMPANION_UNREACHABLE"})
		return
	}
	defer func() { _ = resp.Body.Close() }()
	maps.Copy(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 32<<20))
}
