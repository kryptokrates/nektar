package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/receipt"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
)

func (a *App) registerArchiveRenewRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/archive/renew", a.withOperatorAuth(http.HandlerFunc(a.handleArchiveRenew)))
}

// handleArchiveRenew wraps an existing verified Nektar `.zip` archive intact inside a fresh
// RFC-4998-style evidence renewal envelope (`.nektar/renewals.json` + `.nektar/prior-archive.zip`)
// signed by the local operator node key.
func (a *App) handleArchiveRenew(w http.ResponseWriter, r *http.Request) {
	if a.mem == nil || a.mem.Chain() == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("node wallet unavailable for archive renewal"))
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 68<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("read archive renewal request: %w", err))
		return
	}
	var req struct {
		ZipBase64       string `json:"zipBase64"`
		Reason          string `json:"reason,omitempty"`
		RFC3161TokenB64 string `json:"rfc3161TokenB64,omitempty"`
	}
	if err := json.Unmarshal(rawBody, &req); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}
	priorZip, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.ZipBase64))
	if err != nil || len(priorZip) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("invalid or empty zipBase64 payload"))
		return
	}
	priorRep, err := verifycore.VerifySpaceArchive(r.Context(), priorZip, verifycore.ArchiveVerifyOptions{
		OfflineStructural: true,
	})
	if err != nil || priorRep == nil || !priorRep.OK {
		reason := "prior archive failed verification"
		if err != nil {
			reason = err.Error()
		} else if priorRep != nil && priorRep.Reason != "" {
			reason = priorRep.Reason
		}
		writeErr(w, http.StatusUnprocessableEntity, fmt.Errorf("refusing to renew invalid archive: %s", reason))
		return
	}

	pubHex := strings.ToLower(strings.TrimSpace(a.mem.Chain().IdentityPubHex()))
	if pubHex == "" {
		writeErr(w, http.StatusServiceUnavailable, errors.New("node identity public key unavailable"))
		return
	}
	priorSum := sha256.Sum256(priorZip)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = protocol.ReanchorEvidenceRenewal
	}
	rec := verifycore.ArchiveRenewalRecord{
		Version:            1,
		Format:             verifycore.ArchiveRenewalFormatV1,
		PriorArchiveSHA256: hex.EncodeToString(priorSum[:]),
		PriorFormat:        priorRep.Format,
		RenewedAtUnix:      time.Now().Unix(),
		Reason:             reason,
		RFC3161TokenB64:    strings.TrimSpace(req.RFC3161TokenB64),
		SignerPub:          pubHex,
	}
	if h, bh, ok := a.mem.Chain().LatestCachedTip(); ok {
		rec.NotBeforeHeight = h
		rec.NotBeforeBlockHash = bh
	}
	dig, err := verifycore.ArchiveRenewalDigest(rec)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("compute renewal digest: %w", err))
		return
	}
	sigBytes, err := a.mem.Chain().SignDigest(r.Context(), dig)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("sign renewal digest: %w", err))
		return
	}
	rec.Signature = hex.EncodeToString(sigBytes)

	renewedZip, err := verifycore.BuildRenewedSpaceArchive(priorZip, rec)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("build renewed archive: %w", err))
		return
	}
	newSum := sha256.Sum256(renewedZip)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"format":             verifycore.ArchiveRenewalFormatV1,
		"priorArchiveSha256": rec.PriorArchiveSHA256,
		"archiveSha256":      hex.EncodeToString(newSum[:]),
		"signerPub":          rec.SignerPub,
		"notBeforeHeight":    rec.NotBeforeHeight,
		"renewedAt":          rec.RenewedAtUnix,
		"renewalsVerified":   priorRep.RenewalsVerified + 1,
		"zipBase64":          base64.StdEncoding.EncodeToString(renewedZip),
		"truthNote":          receipt.TruthNote,
	})
}
