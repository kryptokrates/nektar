package server

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/kryptokrates/nektar/internal/importer"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

type httpScanImportRequest struct {
	HomeDir      string `json:"homeDir,omitempty"`
	WorkspaceDir string `json:"workspaceDir,omitempty"`
	Space        string `json:"space,omitempty"`
	DryRun       bool   `json:"dryRun,omitempty"`
}

type httpImportRequest struct {
	Format       string `json:"format,omitempty"`
	Space        string `json:"space,omitempty"`
	Text         string `json:"text,omitempty"`
	ZIPBase64    string `json:"zipBase64,omitempty"`
	IncludeChats bool   `json:"includeChats,omitempty"`
	DryRun       bool   `json:"dryRun,omitempty"`
}

func (a *App) registerRescueImportRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/import/scan", a.withOperatorAuth(http.HandlerFunc(a.handleImportScan)))
	mux.Handle("POST /v1/import", a.withOperatorAuth(http.HandlerFunc(a.handleRescueImport)))
}

func (a *App) handleImportScan(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "memory service unavailable"})
		return
	}
	var req httpScanImportRequest
	if r.Body != nil && r.Body != http.NoBody {
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	notes, sources, err := importer.ScanLocalAgentConfigs(importer.ScanOptions{
		HomeDir:      req.HomeDir,
		WorkspaceDir: req.WorkspaceDir,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if sp := strings.TrimSpace(req.Space); sp != "" {
		for i := range notes {
			notes[i].Space = sp
		}
	}
	rep, err := importer.CommitCandidates(r.Context(), a.mem, importer.FormatScan, notes, sources, req.DryRun)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !req.DryRun && rep.ImportedCount > 0 {
		a.BroadcastDashboardEvent("import")
	}
	writeJSON(w, http.StatusOK, rep)
}

func parseHTTPZIPImport(req httpImportRequest) (importer.Format, []importer.CandidateNote, []string, error) {
	rawZIP, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.ZIPBase64))
	if err != nil {
		return "", nil, nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(rawZIP), int64(len(rawZIP)))
	if err != nil {
		return "", nil, nil, err
	}
	var fmtKind importer.Format
	switch strings.ToLower(strings.TrimSpace(req.Format)) {
	case "claude", "claude_zip", "claude-zip":
		fmtKind = importer.FormatClaudeZIP
	case "chatgpt", "openai", "chatgpt_zip", "chatgpt-zip":
		fmtKind = importer.FormatChatGPTZIP
	default:
		fmtKind, err = importer.SniffZIPFormat(zr)
		if err != nil {
			return "", nil, nil, err
		}
	}
	if fmtKind == importer.FormatClaudeZIP {
		notes, srcs, pErr := importer.ParseClaudeZIP(zr, req.IncludeChats)
		return fmtKind, notes, srcs, pErr
	}
	notes, srcs, pErr := importer.ParseChatGPTZIP(zr)
	return fmtKind, notes, srcs, pErr
}

func (a *App) previewNektarArchiveZIPImport(w http.ResponseWriter, r *http.Request, rawZIP []byte, req httpImportRequest) {
	opts := verifycore.ArchiveVerifyOptions{
		OfflineStructural: a.mem.Chain().Network() == "memory",
	}
	if !opts.OfflineStructural {
		opts.Tracker = a.mem.Chain().Tracker()
	}
	ver, err := verifycore.VerifySpaceArchive(r.Context(), rawZIP, opts)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !ver.OK && !ver.EncryptedVault {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "archive verification failed: " + ver.Reason})
		return
	}
	sp := strings.TrimSpace(req.Space)
	if sp == "" {
		sp = ver.Space
	}
	if sp == "" {
		sp = memory.PersonalSpace
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"format":              importer.FormatNektarZIP,
		"dryRun":              true,
		"totalCandidates":     ver.NotesVerified,
		"importedCount":       ver.NotesVerified,
		"skippedDedupCount":   0,
		"lockedCount":         0,
		"bySpace":             map[string]int{sp: ver.NotesVerified},
		"sources":             []string{sp + ".zip"},
		"archiveVerification": ver,
	})
}

func (a *App) handleNektarArchiveZIPImport(w http.ResponseWriter, r *http.Request, rawZIP []byte, req httpImportRequest) {
	if req.DryRun {
		a.previewNektarArchiveZIPImport(w, r, rawZIP, req)
		return
	}
	cc := CallerContextFor(r.Context(), policy.Principal{})
	p := cc.Principal
	res, err := a.mem.ImportCapsuleAuthorized(r.Context(), rawZIP, "", strings.TrimSpace(req.Space), "", true, &p)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("repo_import")
	writeJSON(w, http.StatusOK, map[string]any{
		"format":            importer.FormatNektarZIP,
		"dryRun":            false,
		"totalCandidates":   res.ImportedFrags,
		"importedCount":     res.ImportedFrags,
		"skippedDedupCount": 0,
		"lockedCount":       0,
		"bySpace":           map[string]int{res.Repo: res.ImportedFrags},
		"repo":              res.Repo,
		"verification":      res.Verification,
	})
}

func (a *App) handleRescueImport(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "memory service unavailable"})
		return
	}
	var req httpImportRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 68<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	var (
		fmtKind importer.Format
		notes   []importer.CandidateNote
		sources []string
		err     error
	)
	if strings.TrimSpace(req.ZIPBase64) != "" {
		rawZIP, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(req.ZIPBase64))
		if decErr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid zipBase64: " + decErr.Error()})
			return
		}
		if verifycore.IsNektarArchiveZIP(rawZIP) {
			a.handleNektarArchiveZIPImport(w, r, rawZIP, req)
			return
		}
		fmtKind, notes, sources, err = parseHTTPZIPImport(req)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	} else {
		fmtKind = importer.FormatText
		sp := strings.TrimSpace(req.Space)
		if sp == "" {
			sp = memory.PersonalSpace
		}
		notes = importer.ParsePlainTextNotes(req.Text, sp)
		sources = []string{"text"}
	}
	if sp := strings.TrimSpace(req.Space); sp != "" {
		for i := range notes {
			notes[i].Space = sp
		}
	}
	rep, err := importer.CommitCandidates(r.Context(), a.mem, fmtKind, notes, sources, req.DryRun)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !req.DryRun && rep.ImportedCount > 0 {
		a.BroadcastDashboardEvent("import")
	}
	writeJSON(w, http.StatusOK, rep)
}
