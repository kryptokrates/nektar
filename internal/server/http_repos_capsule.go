package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/memrepo"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func (a *App) handleRepoProveFields(w http.ResponseWriter, r *http.Request) {
	repo := strings.TrimSpace(r.PathValue("repo"))
	var in struct {
		Seq    int64    `json:"seq,omitempty"`
		Commit string   `json:"commit,omitempty"`
		Fields []string `json:"fields"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	cc := CallerContextFor(r.Context(), policy.Principal{})
	seq := in.Seq
	if seq <= 0 && strings.TrimSpace(in.Commit) != "" {
		c, err := a.mem.ResolveCommitRefAuthorized(r.Context(), repo, in.Commit, cc.Principal)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		seq = c.Seq
	}
	if seq <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "seq or commit is required"})
		return
	}
	if len(in.Fields) == 0 {
		in.Fields = []string{"source", "modelId", "time", "path"}
	}
	fp, err := a.mem.ProveFragmentFieldsAuthorized(r.Context(), repo, seq, in.Fields, cc.Principal)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, fp)
}

func (a *App) handleRepoRotate(w http.ResponseWriter, r *http.Request) {
	repo := strings.TrimSpace(r.PathValue("repo"))
	var in struct {
		NewOwner string `json:"newOwner"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	updated, err := a.mem.RotateShardOwner(r.Context(), repo, in.NewOwner)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("anchor")
	writeJSON(w, http.StatusOK, updated)
}

const (
	archiveZIPContentType = "application/zip"
	capsuleContentType    = "application/vnd.nektar.capsule+cbor"
)

func (a *App) handleRepoExportCapsule(w http.ResponseWriter, r *http.Request) {
	repo := strings.TrimSpace(r.PathValue("repo"))
	branch := strings.TrimSpace(r.URL.Query().Get("branch"))
	since := strings.TrimSpace(r.URL.Query().Get("since"))
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	cc := CallerContextFor(r.Context(), policy.Principal{})
	vaultMode := r.URL.Query().Get("vault") == "1" || strings.EqualFold(r.URL.Query().Get("vault"), "true")
	if vaultMode && !cc.IsOperator {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "operator authentication required for --vault archive export"})
		return
	}
	shareP := memory.ShareableCapsulePrincipal()
	if cc.Principal.Level < shareP.Level {
		shareP = cc.Principal
	}
	accept := strings.ToLower(strings.TrimSpace(r.Header.Get("Accept")))
	if r.URL.Query().Get("download") == "1" || strings.Contains(accept, archiveZIPContentType) || strings.Contains(accept, capsuleContentType) || format == "md" {
		a.serveRepoArchiveDownload(w, r, repoDownloadSpec{
			repo: repo, branch: branch, since: since, format: format,
			vaultMode: vaultMode, shareP: shareP, cc: cc,
		})
		return
	}
	if vaultMode {
		res, _, _, err := a.mem.ExportVaultCapsule(r.Context(), repo, branch, since)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	res, _, _, err := a.mem.ExportCapsuleAuthorized(r.Context(), repo, branch, since, shareP, cc.DisallowBorg)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type repoDownloadSpec struct {
	repo      string
	branch    string
	since     string
	format    string
	vaultMode bool
	shareP    policy.Principal
	cc        CallerContext
}

func (a *App) serveRepoArchiveDownload(w http.ResponseWriter, r *http.Request, spec repoDownloadSpec) {
	safeRepo := strings.ReplaceAll(spec.repo, "/", "-")
	if spec.format == "md" {
		_, rawMD, err := a.mem.ExportPack(r.Context(), memory.PackInput{Space: spec.repo, Branch: spec.branch, Format: "md"})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.md"`, safeRepo))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawMD)
		return
	}
	selfContained := r.URL.Query().Get("selfContained") != "0"
	ext := ".zip"
	if spec.vaultMode {
		ext = "-vault.zip"
	}
	w.Header().Set("Content-Type", archiveZIPContentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s%s"`, safeRepo, ext))
	w.WriteHeader(http.StatusOK)
	expOpts := &memory.CapsuleExportOpts{
		SelfContained: selfContained,
		SignExport:    true,
		Principal:     &spec.shareP,
		DisallowBorg:  spec.cc.DisallowBorg,
	}
	if spec.vaultMode {
		op := spec.cc.Principal
		expOpts.Principal = &op
		expOpts.WrapDEK = a.mem.SelfWrapCapsuleDEK(r.Context())
		expOpts.RecipientPubHex = a.mem.Chain().IdentityPubHex()
	}
	_, _ = a.mem.ExportCapsuleStream(r.Context(), w, spec.repo, spec.branch, spec.since, expOpts)
}

func isBinaryCapsuleContentType(ct string) bool {
	return strings.Contains(ct, archiveZIPContentType) || strings.Contains(ct, capsuleContentType) || strings.Contains(ct, "application/octet-stream")
}

func readArchiveVerifyBody(r *http.Request) ([]byte, error) {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if isBinaryCapsuleContentType(ct) {
		return io.ReadAll(r.Body)
	}
	var in struct {
		ArchiveBase64 string `json:"archiveBase64,omitempty"`
		CapsuleBase64 string `json:"capsuleBase64,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, err
	}
	b64 := strings.TrimSpace(in.ArchiveBase64)
	if b64 == "" {
		b64 = strings.TrimSpace(in.CapsuleBase64)
	}
	if b64 == "" {
		return nil, errors.New("archiveBase64 is required")
	}
	dec, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("invalid base64 archive: %w", err)
	}
	return dec, nil
}

func (a *App) handleVerifySpaceArchive(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Nektar-CSRF")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, memrepo.MaxCapsuleDecodedBytes)
	raw, err := readArchiveVerifyBody(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	opts := verifycore.ArchiveVerifyOptions{
		OfflineStructural: a.mem == nil || a.mem.Chain().Network() == "memory",
	}
	if a.mem != nil && a.mem.Chain().Network() != "memory" {
		opts.Tracker = a.mem.Chain().Tracker()
	}
	rep, err := verifycore.VerifySpaceArchive(r.Context(), raw, opts)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if rep.OK && !rep.EncryptedVault {
		_, dagRep, dErr := memrepo.VerifyCapsuleStream(r.Context(), strings.NewReader(string(raw)), memrepo.CapsuleVerifyOpts{
			Objects:              a.mem.Objects(),
			Tracker:              opts.Tracker,
			MemoryMode:           opts.OfflineStructural,
			AllowMissingExternal: true,
		})
		if dErr != nil {
			rep.OK = false
			rep.Verdict = "red"
			rep.Reason = dErr.Error()
		} else if dagRep != nil && !dagRep.OK {
			rep.OK = false
			rep.Verdict = "red"
			rep.Reason = dagRep.Reason
		}
	}
	writeJSON(w, http.StatusOK, rep)
}

func (a *App) handleRepoInspectCapsule(w http.ResponseWriter, r *http.Request) {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	targetRepo := strings.TrimSpace(r.URL.Query().Get("repo"))
	cc := CallerContextFor(r.Context(), policy.Principal{})
	if isBinaryCapsuleContentType(ct) {
		r.Body = http.MaxBytesReader(w, r.Body, memrepo.MaxCapsuleDecodedBytes)
		res, err := a.mem.InspectCapsuleStream(r.Context(), r.Body, targetRepo, cc.Principal, cc.DisallowBorg, nil)
		if err != nil {
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "capsule payload exceeds maximum allowed size"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, memrepo.MaxCapsuleDecodedBytes)
	var in struct {
		ArchiveBase64 string `json:"archiveBase64,omitempty"`
		CapsuleBase64 string `json:"capsuleBase64,omitempty"`
		ChirpURL      string `json:"chirpUrl,omitempty"`
		TargetRepo    string `json:"targetRepo,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "archive payload exceeds maximum allowed size"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if in.TargetRepo != "" {
		targetRepo = in.TargetRepo
	}
	var raw []byte
	b64 := strings.TrimSpace(in.ArchiveBase64)
	if b64 == "" {
		b64 = strings.TrimSpace(in.CapsuleBase64)
	}
	if b64 != "" {
		dec, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid archiveBase64: " + err.Error()})
			return
		}
		raw = dec
	} else if strings.TrimSpace(in.ChirpURL) != "" {
		resolved, err := bstack.ResolveChirp(a.mem.Objects(), strings.TrimSpace(in.ChirpURL))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "resolve chirp: " + err.Error()})
			return
		}
		raw = resolved
	}
	if len(raw) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "empty capsule payload"})
		return
	}
	res, err := a.mem.InspectCapsuleAuthorized(r.Context(), raw, targetRepo, cc.Principal, cc.DisallowBorg)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleRepoImportCapsule(w http.ResponseWriter, r *http.Request) {
	cc := CallerContextFor(r.Context(), policy.Principal{})
	var principalPtr *policy.Principal
	if cc.FromHTTP {
		p := cc.Principal
		principalPtr = &p
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if isBinaryCapsuleContentType(ct) {
		r.Body = http.MaxBytesReader(w, r.Body, memrepo.MaxCapsuleDecodedBytes)
		targetRepo := strings.TrimSpace(r.URL.Query().Get("repo"))
		targetBranch := strings.TrimSpace(r.URL.Query().Get("branch"))
		merge := r.URL.Query().Get("merge") != "0"
		res, err := a.mem.ImportCapsuleStream(r.Context(), r.Body, targetRepo, targetBranch, merge, principalPtr, nil)
		if err != nil {
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "capsule payload exceeds maximum allowed size"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		a.BroadcastDashboardEvent("repo_import")
		writeJSON(w, http.StatusOK, res)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, memrepo.MaxCapsuleDecodedBytes)
	var in struct {
		ChirpURL      string `json:"chirpUrl,omitempty"`
		ArchiveBase64 string `json:"archiveBase64,omitempty"`
		CapsuleBase64 string `json:"capsuleBase64,omitempty"`
		TargetRepo    string `json:"targetRepo,omitempty"`
		TargetMemory  string `json:"targetMemory,omitempty"`
		TargetBranch  string `json:"targetBranch,omitempty"`
		MergeIntoMain *bool  `json:"mergeIntoMain,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "archive payload exceeds maximum allowed size"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if strings.TrimSpace(in.TargetRepo) == "" && strings.TrimSpace(in.TargetMemory) != "" {
		in.TargetRepo = in.TargetMemory
	}
	var raw []byte
	b64 := strings.TrimSpace(in.ArchiveBase64)
	if b64 == "" {
		b64 = strings.TrimSpace(in.CapsuleBase64)
	}
	if b64 != "" {
		dec, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid archiveBase64: " + err.Error()})
			return
		}
		raw = dec
	}
	merge := true
	if in.MergeIntoMain != nil {
		merge = *in.MergeIntoMain
	}
	res, err := a.mem.ImportCapsuleAuthorized(r.Context(), raw, in.ChirpURL, in.TargetRepo, in.TargetBranch, merge, principalPtr)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("repo_import")
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleRepoCheckout(w http.ResponseWriter, r *http.Request) {
	repo := strings.TrimSpace(r.PathValue("repo"))
	if err := memory.ValidateShardName(repo, false); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	var in struct {
		Branch string `json:"branch,omitempty"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in)
	baseDir := strings.TrimSpace(a.cfg.DataDir)
	if baseDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			baseDir = filepath.Join(home, ".nektar")
		} else {
			baseDir = "."
		}
	}
	safeRepo := strings.ReplaceAll(repo, "/", "_")
	destDir := filepath.Join(baseDir, "repos", safeRepo)
	res, err := a.mem.CheckoutGitWorkspace(r.Context(), repo, in.Branch, destDir)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}
