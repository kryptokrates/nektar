package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/memory"
)

func (a *App) registerILangCoreRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/ilang/compile", a.withAuth(http.HandlerFunc(a.handleILangCompile)))
	mux.Handle("GET /v1/ilang/packs", a.withAuth(http.HandlerFunc(a.handleILangPacksList)))
	mux.Handle("POST /v1/ilang/packs/{id}/apply", a.withOperatorAuth(http.HandlerFunc(a.handleILangPackApply)))
	mux.Handle("POST /v1/lawbook/{shard}/sync-ilang", a.withOperatorAuth(http.HandlerFunc(a.handleLawBookSyncVerifiedILang)))
}

func (a *App) handleLawBookSyncVerifiedILang(w http.ResponseWriter, r *http.Request) {
	var in memory.SyncSpaceILangInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if sh := strings.TrimSpace(r.PathValue("shard")); sh != "" {
		in.Shard = sh
	}
	callerIsOperator := true
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth {
		callerIsOperator = auth.IsOperator
	}
	res, err := a.mem.SyncVerifiedSpaceILang(r.Context(), in, callerIsOperator)
	if err != nil {
		switch {
		case errors.Is(err, memory.ErrProvenanceSignatureRequired):
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": err.Error(),
				"code":  "ERR_PROVENANCE_SIGNATURE_REQUIRED",
			})
		case errors.Is(err, memory.ErrDoorOwnerKeyMismatch):
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": err.Error(),
				"code":  "ERR_DOOR_OWNER_MISMATCH",
			})
		default:
			writeErr(w, http.StatusUnprocessableEntity, err)
		}
		return
	}
	a.BroadcastDashboardEvent("lawbook_updated")
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleILangCompile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Shard       string           `json:"shard,omitempty"`
		Tier        int              `json:"tier,omitempty"`
		ILangSource string           `json:"ilangSource"`
		JudgeBlock  string           `json:"judgeBlock,omitempty"`
		VectorBPS   map[string]int64 `json:"vectorBps,omitempty"`
		Verb        string           `json:"verb,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	resp := map[string]any{"ok": true, "compilerVersion": ilangcore.CompilerVersion}
	if strings.TrimSpace(req.ILangSource) != "" {
		unit, err := a.mem.CompileILangForShard(req.Shard, req.ILangSource, req.Tier)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err)
			return
		}
		resp["compiled"] = unit
		resp["allGroundAtoms"] = unit.AllGroundAtoms()
		resp["allLawBookRules"] = unit.AllLawBookRules()
	}
	if strings.TrimSpace(req.JudgeBlock) != "" || len(req.VectorBPS) > 0 {
		attrs, verdict, forged := ilangcore.AttachZeroTrustJudgeAttrsWithAction(
			nil, req.JudgeBlock, req.VectorBPS, ilangcore.ActionClampContext{Verb: req.Verb},
		)
		resp["fv5Verdict"] = verdict
		resp["fv5Forged"] = forged
		resp["contextAttrs"] = attrs
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) handleILangPacksList(w http.ResponseWriter, r *http.Request) {
	packs, err := ilangpack.ListPacks()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	var activeRules []string
	var policyRoot string
	if dag := a.mem.PolicyDAG(); dag != nil {
		activeRules = dag.Rules()
		policyRoot = dag.RootHex()
	}
	type packItem struct {
		ilangpack.PackSpec
		Installed bool `json:"installed"`
	}
	items := make([]packItem, 0, len(packs))
	for _, p := range packs {
		installed := len(p.PolicyDAGRules) > 0
		for _, pr := range p.PolicyDAGRules {
			if !slices.Contains(activeRules, pr) {
				installed = false
				break
			}
		}
		items = append(items, packItem{PackSpec: p, Installed: installed})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"compilerVersion": ilangcore.CompilerVersion,
		"policyRoot":      policyRoot,
		"packs":           items,
	})
}

func (a *App) handleILangPackApply(w http.ResponseWriter, r *http.Request) {
	packID := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Shard string `json:"shard,omitempty"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	pack, dag, err := a.mem.ApplyILangPack(r.Context(), req.Shard, packID)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	a.BroadcastDashboardEvent("policy_updated")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"compilerVersion": ilangcore.CompilerVersion,
		"pack":            pack,
		"policyRoot":      dag.RootHex(),
		"ruleCount":       len(dag.Rules()),
		"rules":           dag.Rules(),
	})
}
