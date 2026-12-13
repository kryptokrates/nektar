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
