package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
)

var reProofCardArchiveScript = regexp.MustCompile(`(?is)<script[^>]+id=["']nektar-archive["'][^>]*>(.*?)</script>`)

type artifactRetractionReport struct {
	OK             bool                `json:"ok"`
	Retracted      bool                `json:"retracted"`
	RefusalCode    string              `json:"refusalCode,omitempty"`
	Target         string              `json:"target"`
	Kind           string              `json:"kind"`
	Network        string              `json:"network"`
	Reason         string              `json:"reason,omitempty"`
	Outpoints      []chain.SpendStatus `json:"outpoints"`
	SpentOutpoints []chain.SpendStatus `json:"spentOutpoints,omitempty"`
	CheckedAtUTC   string              `json:"checkedAtUtc"`
}

func spendCheckOptsFromEnv(netName string) chain.SpendCheckOptions {
	urls := parseCSVEnv("NEKTAR_SPEND_CHECK_URLS")
	hc := sysutil.SafeHTTPClientForNetwork(netName, 12*time.Second)
	if len(urls) > 0 && allLoopbackSpendURLs(urls) {
		hc = &http.Client{Timeout: 12 * time.Second}
	}
	return chain.SpendCheckOptions{
		BaseURLs:   urls,
		HTTPClient: hc,
	}
}

func allLoopbackSpendURLs(urls []string) bool {
	for _, raw := range urls {
		lower := strings.ToLower(strings.TrimSpace(raw))
		if !strings.HasPrefix(lower, "http://127.0.0.1") &&
			!strings.HasPrefix(lower, "http://localhost") &&
			!strings.HasPrefix(lower, "http://[::1]") {
			return false
		}
	}
	return true
}

func appendUniqueOutpoint(dst []chain.OutpointRef, seen map[string]bool, txid string, vout uint32) []chain.OutpointRef {
	ref, err := chain.ParseOutpointRef(fmt.Sprintf("%s:%d", strings.TrimSpace(txid), vout))
	if err != nil {
		return dst
	}
	key := ref.String()
	if seen[key] {
		return dst
	}
	seen[key] = true
	return append(dst, ref)
}

func extractOutpointsFromAuditBundle(raw []byte) ([]chain.OutpointRef, error) {
	var b verifycore.AuditBundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var out []chain.OutpointRef
	addEvidence := func(ev verifycore.AuditFragmentEvidence) {
		if ev.Proof != nil && ev.Proof.Anchor.TxID != "" {
			out = appendUniqueOutpoint(out, seen, ev.Proof.Anchor.TxID, 0)
		}
		if ev.SponsoredProof != nil && ev.SponsoredProof.HubProof.Anchor.TxID != "" {
			out = appendUniqueOutpoint(out, seen, ev.SponsoredProof.HubProof.Anchor.TxID, 0)
		}
	}
	if b.ReceiptProof != nil && b.ReceiptProof.Anchor.TxID != "" {
		out = appendUniqueOutpoint(out, seen, b.ReceiptProof.Anchor.TxID, 0)
	}
	for _, ev := range b.Citations {
		addEvidence(ev)
	}
	for _, ev := range b.Rules {
		addEvidence(ev)
	}
	if b.PolicyFragment != nil {
		addEvidence(*b.PolicyFragment)
	}
	for _, ev := range b.TraceEvidence {
		addEvidence(ev)
	}
	return out, nil
}

func extractOutpointsFromZipBytes(zipBytes []byte) ([]chain.OutpointRef, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("open zip: %w", err)
	}
	seen := make(map[string]bool)
	var out []chain.OutpointRef
	for _, f := range zr.File {
		low := strings.ToLower(f.Name)
		if !strings.HasSuffix(low, ".json") || f.UncompressedSize64 > 4<<20 {
			continue
		}
		if low != ".nektar/proof.json" && low != ".nektar/manifest.json" && !strings.HasPrefix(low, "anchors/") {
			continue
		}
		rc, oErr := f.Open()
		if oErr != nil {
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(rc, 4<<20))
		_ = rc.Close()
		var generic any
		if json.Unmarshal(data, &generic) != nil {
			continue
		}
		collectTxIDsFromJSON(generic, func(txid string, vout uint32) {
			out = appendUniqueOutpoint(out, seen, txid, vout)
		})
	}
	return out, nil
}

func collectTxIDsFromJSON(v any, emit func(txid string, vout uint32)) {
	switch x := v.(type) {
	case map[string]any:
		var vout uint32
		if vf, ok := x["vout"].(float64); ok && vf >= 0 {
			vout = uint32(vf)
		}
		for k, val := range x {
			lk := strings.ToLower(k)
			if s, ok := val.(string); ok && (lk == "txid" || lk == "anchortxid" || lk == "witnessoutpoint" || lk == "outpoint") {
				if ref, err := chain.ParseOutpointRef(s); err == nil {
					if strings.Contains(s, ":") {
						emit(ref.TxID, ref.Vout)
					} else {
						emit(ref.TxID, vout)
					}
				}
				continue
			}
			collectTxIDsFromJSON(val, emit)
		}
	case []any:
		for _, item := range x {
			collectTxIDsFromJSON(item, emit)
		}
	}
}

func extractArtifactOutpoints(target string) ([]chain.OutpointRef, string, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return nil, "", errors.New("target artifact or txid:vout required")
	}
	if ref, err := chain.ParseOutpointRef(trimmed); err == nil {
		return []chain.OutpointRef{ref}, "outpoint", nil
	}
	cleanPath := filepath.Clean(trimmed)
	raw, err := os.ReadFile(cleanPath) //nolint:gosec // operator-specified CLI artifact path
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", target, err)
	}
	low := strings.ToLower(cleanPath)
	switch {
	case strings.HasSuffix(low, ".html"):
		m := reProofCardArchiveScript.FindSubmatch(raw)
		if len(m) < 2 {
			return nil, "proof.html", errors.New("no embedded nektar-archive script block found in HTML")
		}
		b64 := strings.Join(strings.Fields(string(m[1])), "")
		zipBytes, dErr := base64.StdEncoding.DecodeString(b64)
		if dErr != nil {
			return nil, "proof.html", fmt.Errorf("decode embedded archive base64: %w", dErr)
		}
		refs, zErr := extractOutpointsFromZipBytes(zipBytes)
		return refs, "proof.html", zErr
	case strings.HasSuffix(low, ".zip"):
		refs, zErr := extractOutpointsFromZipBytes(raw)
		return refs, "zip", zErr
	case strings.HasSuffix(low, ".json"):
		refs, jErr := extractOutpointsFromAuditBundle(raw)
		return refs, "receipt.json", jErr
	default:
		return nil, "", fmt.Errorf("unsupported target %q (expected .proof.html, .zip, .receipt.json, or txid:vout)", target)
	}
}

func checkArtifactRetracted(ctx context.Context, target, netName string, opts chain.SpendCheckOptions) (*artifactRetractionReport, error) {
	refs, kind, err := extractArtifactOutpoints(target)
	if err != nil {
		return nil, err
	}
	effNet := protocol.NormalizeNetwork(netName)
	if effNet == "" {
		effNet = "main"
	}
	rep := &artifactRetractionReport{
		OK:           true,
		Target:       target,
		Kind:         kind,
		Network:      effNet,
		Outpoints:    make([]chain.SpendStatus, 0, len(refs)),
		CheckedAtUTC: time.Now().UTC().Format(time.RFC3339),
	}
	for _, ref := range refs {
		st, sErr := chain.CheckOutpointSpent(ctx, effNet, ref, opts)
		if sErr != nil {
			return nil, fmt.Errorf("check witness %s: %w", ref.String(), sErr)
		}
		rep.Outpoints = append(rep.Outpoints, *st)
		if st.Spent {
			rep.Retracted = true
			rep.OK = false
			rep.RefusalCode = verifycore.RefusalRetracted
			rep.SpentOutpoints = append(rep.SpentOutpoints, *st)
		}
	}
	if rep.Retracted {
		first := rep.SpentOutpoints[0]
		rep.Reason = fmt.Sprintf("artifact witness UTXO %s was spent (retracted) in tx %s", first.Outpoint, first.SpendingTxID)
	}
	return rep, nil
}

func enforceNotRetractedCLI(target, netFlag string, asJSON bool) error {
	netName := strings.TrimSpace(netFlag)
	if netName == "" {
		netName = envOr("NEKTAR_NETWORK", "main")
	}
	if strings.EqualFold(netName, "memory") {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rep, err := checkArtifactRetracted(ctx, target, netName, spendCheckOptsFromEnv(netName))
	if err != nil {
		return fmt.Errorf("retraction check failed: %w", err)
	}
	if rep.Retracted {
		if asJSON {
			_ = printJSON(rep)
		} else {
			fmt.Printf("✗ %s — %s\n", rep.RefusalCode, target)
			fmt.Printf("  Reason:  %s\n", rep.Reason)
		}
		return cliExitError{
			Code:   verifycore.ExitCodeForRefusal(verifycore.RefusalRetracted),
			Msg:    fmt.Sprintf("%s: %s", verifycore.RefusalRetracted, rep.Reason),
			Silent: true,
		}
	}
	return nil
}

func cmdRetract(args []string) error {
	fs := flag.NewFlagSet("retract", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: nektar retract <proof.html | archive.zip | receipt.json | txid:vout> [flags]\n\nInspect or retract a single anchored artifact by checking/spending its witness UTXO without revoking your identity key.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	reasonFlag := fs.String("reason", "", "Optional human note explaining why this artifact is being retracted")
	dryRun := fs.Bool("dry-run", false, "Inspect witness outpoint(s) and on-chain spend status without broadcasting a spend")
	getNet := registerNetworkFlags(fs, "")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON output")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		fs.Usage()
		return errors.New("retract requires a target (.proof.html, .zip, .receipt.json, or txid:vout)")
	}
	target := strings.TrimSpace(pos[0])
	netName := getNet()
	if netName == "" {
		netName = envOr("NEKTAR_NETWORK", "main")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	rep, err := checkArtifactRetracted(ctx, target, netName, spendCheckOptsFromEnv(netName))
	if err != nil {
		return err
	}
	if len(rep.Outpoints) == 0 {
		return fmt.Errorf("no on-chain witness outpoints found in %s (artifact is unanchored or local-only)", target)
	}
	if *asJSON {
		return printJSON(map[string]any{
			"ok":         true,
			"dryRun":     *dryRun,
			"reason":     strings.TrimSpace(*reasonFlag),
			"retraction": rep,
			"verifyHint": fmt.Sprintf("nektar verify --check-retracted %s", target),
			"nextAction": retractNextAction(rep, *dryRun),
		})
	}
	if rep.Retracted {
		fmt.Printf("✓ ALREADY RETRACTED (%s) — %s\n", rep.RefusalCode, target)
		for _, sp := range rep.SpentOutpoints {
			fmt.Printf("  Witness %s spent in tx %s\n", sp.Outpoint, sp.SpendingTxID)
		}
		fmt.Printf("  Verifiers running `nektar verify --check-retracted %s` will refuse this artifact.\n", target)
		return nil
	}
	fmt.Printf("Witness outpoint(s) for %s (%s · %s):\n", target, rep.Kind, rep.Network)
	for _, op := range rep.Outpoints {
		fmt.Printf("  - %s (status: unspent)\n", op.Outpoint)
	}
	if strings.TrimSpace(*reasonFlag) != "" {
		fmt.Printf("  Reason: %s\n", strings.TrimSpace(*reasonFlag))
	}
	if *dryRun {
		fmt.Printf("  Dry-run complete. Spend the witness outpoint above from the funding wallet to retract only this artifact; verifiers check via `nektar verify --check-retracted %s`.\n", target)
		return nil
	}
	return fmt.Errorf("witness outpoint %s is currently unspent; spend it from the owning wallet to mark this artifact REFUSED-RETRACTED (use --dry-run to inspect without spending)", rep.Outpoints[0].Outpoint)
}

func retractNextAction(rep *artifactRetractionReport, dryRun bool) string {
	if rep.Retracted {
		return "already_retracted"
	}
	if dryRun {
		return "spend_witness_outpoint_to_retract"
	}
	return "wallet_spend_required"
}
