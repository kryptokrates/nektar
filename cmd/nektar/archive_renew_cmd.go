package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/receipt"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
)

func unwrapInnerPriorZipIfRenewed(zipBytes []byte) []byte {
	cur := zipBytes
	for range 16 {
		zr, err := zip.NewReader(bytes.NewReader(cur), int64(len(cur)))
		if err != nil {
			return cur
		}
		var inner []byte
		for _, f := range zr.File {
			if f.Name == verifycore.ArchivePriorZipPath && f.UncompressedSize64 <= 64<<20 {
				if rc, oErr := f.Open(); oErr == nil {
					inner, _ = io.ReadAll(io.LimitReader(rc, 64<<20))
					_ = rc.Close()
				}
				break
			}
		}
		if len(inner) == 0 {
			return cur
		}
		cur = inner
	}
	return cur
}

type renewedArchiveResult struct {
	renewedZip   []byte
	signerPub    string
	notBeforeH   uint32
	priorHashHex string
}

func renewArchiveViaDaemon(ctx context.Context, info *server.DaemonInfo, priorZip []byte) (renewedArchiveResult, error) {
	rawOut, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/archive/renew", map[string]any{
		"zipBase64": base64.StdEncoding.EncodeToString(priorZip),
		"reason":    protocol.ReanchorEvidenceRenewal,
	})
	if err != nil {
		return renewedArchiveResult{}, err
	}
	m, _ := rawOut.(map[string]any)
	b64, _ := m["zipBase64"].(string)
	renewedZip, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(renewedZip) == 0 {
		return renewedArchiveResult{}, errors.New("daemon returned invalid renewed archive payload")
	}
	res := renewedArchiveResult{
		renewedZip:   renewedZip,
		signerPub:    stringField(m, "signerPub"),
		priorHashHex: stringField(m, "priorArchiveSha256"),
	}
	if h, okH := m["notBeforeHeight"].(float64); okH && h > 0 {
		res.notBeforeH = uint32(h)
	}
	return res, nil
}

func renewArchiveLocalOffline(ctx context.Context, priorZip []byte, dataDir, netName string) (renewedArchiveResult, error) {
	priorRep, vErr := verifycore.VerifySpaceArchive(ctx, priorZip, verifycore.ArchiveVerifyOptions{
		OfflineStructural: true,
	})
	if vErr != nil || priorRep == nil || !priorRep.OK {
		return renewedArchiveResult{}, fmt.Errorf("refusing to renew invalid archive: %s", renewalFailureReason(priorRep, vErr))
	}
	dir := resolveMemoryDataDir(dataDir, netName)
	mem, cleanup, oErr := openMemoryNode(ctx, netName, dir)
	if oErr != nil {
		return renewedArchiveResult{}, oErr
	}
	defer cleanup()

	signerPub := strings.ToLower(strings.TrimSpace(mem.Chain().IdentityPubHex()))
	pSum := sha256.Sum256(priorZip)
	priorHashHex := hex.EncodeToString(pSum[:])
	rec := verifycore.ArchiveRenewalRecord{
		Version:            1,
		Format:             verifycore.ArchiveRenewalFormatV1,
		PriorArchiveSHA256: priorHashHex,
		PriorFormat:        priorRep.Format,
		RenewedAtUnix:      time.Now().Unix(),
		Reason:             protocol.ReanchorEvidenceRenewal,
		SignerPub:          signerPub,
	}
	var notBeforeH uint32
	if h, bh, ok := mem.Chain().LatestCachedTip(); ok {
		rec.NotBeforeHeight = h
		rec.NotBeforeBlockHash = bh
		notBeforeH = h
	}
	dig, dErr := verifycore.ArchiveRenewalDigest(rec)
	if dErr != nil {
		return renewedArchiveResult{}, dErr
	}
	sig, sErr := mem.Chain().SignDigest(ctx, dig)
	if sErr != nil {
		return renewedArchiveResult{}, sErr
	}
	rec.Signature = hex.EncodeToString(sig)
	renewedZip, err := verifycore.BuildRenewedSpaceArchive(priorZip, rec)
	if err != nil {
		return renewedArchiveResult{}, err
	}
	return renewedArchiveResult{
		renewedZip:   renewedZip,
		signerPub:    signerPub,
		notBeforeH:   notBeforeH,
		priorHashHex: priorHashHex,
	}, nil
}

func renewalFailureReason(rep *verifycore.ArchiveVerifyReport, err error) string {
	if err != nil {
		return err.Error()
	}
	if rep != nil && rep.Reason != "" {
		return rep.Reason
	}
	return "prior archive failed verification"
}

func stringField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func renewArchiveFileCLI(inPath, outPath, dataDir, netName string, asJSON bool) error {
	cleanIn := filepath.Clean(strings.TrimSpace(inPath))
	if cleanIn == "" || cleanIn == "." {
		return errors.New("verify -renew requires an input .zip archive path")
	}
	priorZip, err := os.ReadFile(cleanIn) //nolint:gosec // CLI operator-specified archive path
	if err != nil {
		return fmt.Errorf("read input archive %s: %w", inPath, err)
	}
	if !verifycore.IsNektarArchiveZIP(priorZip) {
		return fmt.Errorf("%s is not a valid Nektar .zip archive", inPath)
	}
	cleanOut := strings.TrimSpace(outPath)
	if cleanOut == "" {
		base := strings.TrimSuffix(cleanIn, filepath.Ext(cleanIn))
		cleanOut = base + ".renewed.zip"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var res renewedArchiveResult
	if info, ok := detectDaemon(dataDir, netName); ok && info != nil {
		res, err = renewArchiveViaDaemon(ctx, info, priorZip)
	} else {
		res, err = renewArchiveLocalOffline(ctx, priorZip, dataDir, netName)
	}
	if err != nil {
		return err
	}

	verRep, vErr := verifycore.VerifySpaceArchive(ctx, res.renewedZip, verifycore.ArchiveVerifyOptions{
		OfflineStructural: true,
		RequireSignature:  true,
	})
	if vErr != nil {
		return fmt.Errorf("self-verification of renewed archive failed: %w", vErr)
	}
	if verRep == nil || !verRep.OK {
		return fmt.Errorf("self-verification of renewed archive failed: %s", renewalFailureReason(verRep, nil))
	}
	if err := os.WriteFile(filepath.Clean(cleanOut), res.renewedZip, 0o600); err != nil { //nolint:gosec // CLI operator-specified output path
		return err
	}
	return printRenewedArchiveOutput(inPath, cleanOut, res, verRep.RenewalsVerified, asJSON)
}

func printRenewedArchiveOutput(inPath, cleanOut string, res renewedArchiveResult, renewalsVerified int, asJSON bool) error {
	newSum := sha256.Sum256(res.renewedZip)
	if asJSON {
		return printJSON(map[string]any{
			"ok":                 true,
			"in":                 inPath,
			"out":                cleanOut,
			"priorArchiveSha256": res.priorHashHex,
			"archiveSha256":      hex.EncodeToString(newSum[:]),
			"signerPub":          res.signerPub,
			"notBeforeHeight":    res.notBeforeH,
			"renewalsVerified":   renewalsVerified,
			"truthNote":          receipt.TruthNote,
		})
	}
	fmt.Printf("✓ RENEWED  %s -> %s (%d renewal(s) verified)\n", inPath, cleanOut, renewalsVerified)
	fmt.Printf("  Prior SHA-256: %s\n", res.priorHashHex)
	fmt.Printf("  New SHA-256:   %s\n", hex.EncodeToString(newSum[:]))
	if res.notBeforeH > 0 {
		fmt.Printf("  Not-before:    block #%d\n", res.notBeforeH)
	}
	fmt.Printf("  %s\n", receipt.TruthNote)
	return nil
}
