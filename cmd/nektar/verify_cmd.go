package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction/chaintracker"

	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/memrepo"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/sysutil"
)

func firstNonEmptyCLI(vals ...string) string {
	return sysutil.FirstNonEmpty(vals...)
}

func looksLikeLocalArtifactPath(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, ".json") ||
		strings.HasSuffix(lower, ".md") ||
		strings.HasSuffix(lower, ".markdown") ||
		strings.ContainsAny(p, `/\`)
}

func cmdVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: nektar verify [note.md | proof.json | lawbook.json | nektarr1.*] [flags]\n\nRun bare 'nektar verify' inside a project to audit workspace memory integrity, Contextual Drift, and safety rules.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	token := fs.String("token", "", "Proof token (nektarr1.* | nektarp1.*)")
	bundlePath := fs.String("bundle", "", "Verify a standalone offline §16 AuditBundle JSON file (zero SQLite required)")
	exportBundle := fs.String("export-bundle", "", "Export a self-contained §16 AuditBundle JSON file for -token")
	trustedDAGRoot := fs.String("policy-dag-root", "", "Optional pinned 64-hex PolicyDAG Merkle root for -bundle")
	queryAtom := fs.String("query", "", "Optional query atom for offline signed JSON Rules replay")
	expectedPub := fs.String("issuer-pub", "", "Optional pinned 66-hex issuer pubkey for JSON Rules snapshot or nektarp1.* token")
	netName := fs.String("network", "", "Network for SPV verification (testnet|main|memory)")
	offlineStructural := fs.Bool("offline-structural", false, "Skip witnessed PoW header verification on bundles")
	offlineMode := fs.Bool("offline", false, "Disable all network calls including automatic Overlay Hub freshness checks")
	allowUnanchored := fs.Bool("allow-unanchored", false, "Accept signed unanchored draft bundles / proof tokens")
	checkRetracted := fs.Bool("check-retracted", false, "Query on-chain witness UTXO spend status; refuse retracted artifacts with REFUSED-RETRACTED")
	checkFresh := fs.Bool("check-fresh", false, "Query Overlay Hubs + blinded SMT witness to check if cited fragments were superseded, contradicted, or forgotten")
	showUTXO := fs.Bool("show-utxo", false, "Resolve and display decoded fields of the latest unspent NektarAnchor UTXO output")
	freshHubs := fs.String("fresh-hubs", "", "Comma-separated Overlay Hub origins for -check-fresh (defaults to overlay.nektar.run, overlay2.nektar.run)")
	dataDir := fs.String("data-dir", "", "Data directory override")
	workspaceMode := fs.Bool("workspace", false, "Run the 4-pillar Workspace Memory & Rules audit for the current directory")
	cwdFlag := fs.String("cwd", "", "Workspace directory override for bare `nektar verify` / -workspace")
	strictMode := fs.Bool("strict", false, "Exit non-zero on code-drifted or stale workspace memories")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON output")
	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}

	if bp := strings.TrimSpace(*bundlePath); bp != "" {
		return verifyAuditBundleFileCLI(bp, *netName, *offlineStructural, *allowUnanchored, *trustedDAGRoot, *asJSON)
	}

	target := strings.TrimSpace(*token)
	if target == "" && len(pos) > 0 {
		target = strings.TrimSpace(pos[0])
	}

	if outPath := strings.TrimSpace(*exportBundle); outPath != "" {
		return exportAuditBundleFileCLI(target, outPath, *dataDir, *netName)
	}

	// Fail closed if the target looks like a local file path that does not exist on disk.
	if looksLikeLocalArtifactPath(target) {
		cleanPath := filepath.Clean(target)
		if _, statErr := os.Stat(cleanPath); statErr != nil { //nolint:gosec // CLI argument path intentionally inspected by operator
			return fmt.Errorf("file not found: %s", target)
		}
	}

	// Markdown document on disk with embedded receipt tokens.
	if isMarkdownFileOnDisk(target) {
		return verifyMarkdownArtifactCLI(mdVerifyCLIOpts{
			filePath:          target,
			dataDir:           *dataDir,
			netName:           *netName,
			offlineStructural: *offlineStructural,
			allowUnanchored:   *allowUnanchored,
			asJSON:            *asJSON,
		})
	}
	// Standalone .receipt.json / AuditBundle JSON file on disk (zero daemon / zero SQLite required).
	if isAuditBundleFileOnDisk(target) {
		if err := verifyAuditBundleFileCLI(target, *netName, *offlineStructural, *allowUnanchored, *trustedDAGRoot, *asJSON); err != nil {
			return err
		}
		if *checkRetracted {
			if err := enforceNotRetractedCLI(target, *netName, *asJSON); err != nil {
				return err
			}
		}
		if *checkFresh || *showUTXO || (!*asJSON && !*offlineMode && !*offlineStructural && strings.TrimSpace(os.Getenv("NEKTAR_OFFLINE")) != "1" && !strings.EqualFold(strings.TrimSpace(*netName), "memory")) {
			if err := enforceFreshnessCLI(target, *netName, *offlineStructural, *freshHubs, *showUTXO, *asJSON); err != nil {
				return err
			}
		}
		return nil
	}
	// Signed §17 InstanceDAGBundle JSON file on disk (zero daemon / zero SQLite required).
	if isInstanceDAGFileOnDisk(target) {
		return verifyInstanceDAGFileCLI(target)
	}
	// Self-contained offline proof-header token (nektarp1.* — zero daemon / zero SQLite required).
	if strings.HasPrefix(target, "nektarp1.") {
		return verifyProofHeaderTokenCLI(target, *expectedPub, *offlineStructural, *allowUnanchored)
	}
	// Grounding/verdict receipt token (nektarr1.* or explicit -token).
	if strings.TrimSpace(*token) != "" || strings.HasPrefix(target, "nektarr1.") {
		return verifyReceiptCLI(target, *dataDir, *netName, *offlineMode)
	}
	// Signed JSON Rules snapshot (nektar-lawbook/json).
	if isLawBookJSONOnDisk(target) {
		return verifyLawBookJSONFileCLI(target, *queryAtom, *expectedPub)
	}
	// Canonical MemoryPacket (nektar-memory-packet).
	if isBundleJSONFileOnDisk(target) {
		return verifyBundleJSONFileCLI(target, *netName, *offlineStructural, *asJSON)
	}
	// Zero-argument `nektar verify` (when NEKTAR_MEMORY is unset) or explicit `-workspace` runs the 4-pillar Workspace Memory & Safety Audit.
	if *workspaceMode || (target == "" && strings.TrimSpace(os.Getenv("NEKTAR_MEMORY")) == "") {
		return verifyWorkspaceAndSafetyCLI(*cwdFlag, *netName, *strictMode, *asJSON)
	}
	// Local Rules shard chain & Merkle Automaton verification.
	dir := resolveMemoryDataDir(*dataDir, *netName)
	shardName := firstNonEmptyCLI(target, os.Getenv("NEKTAR_MEMORY"), "default")
	if info, ok := detectDaemon(*dataDir, *netName); ok {
		out, cErr := callLiveTool(info, "ledger", map[string]any{"action": "state", "ledger": shardName})
		if cErr != nil {
			return cErr
		}
		return printJSON(out)
	}
	ctx := context.Background()
	mem, cleanup, err := openMemoryNode(ctx, *netName, dir)
	if err != nil {
		return err
	}
	defer cleanup()
	rep, err := mem.VerifyShardChain(shardName)
	if err != nil {
		return err
	}
	return printJSON(rep)
}

func isInstanceDAGFileOnDisk(p string) bool {
	if p == "" || !strings.HasSuffix(strings.ToLower(p), ".json") {
		return false
	}
	raw, err := os.ReadFile(p) //nolint:gosec // G304: user-specified CLI artifact path
	if err != nil {
		return false
	}
	var probe struct {
		HeadMMRRoot string          `json:"headMmrRoot"`
		Vertices    json.RawMessage `json:"vertices"`
	}
	return json.Unmarshal(raw, &probe) == nil && probe.HeadMMRRoot != "" && len(probe.Vertices) > 0
}

func verifyInstanceDAGFileCLI(p string) error {
	raw, err := os.ReadFile(p) //nolint:gosec // G304: user-specified CLI artifact path
	if err != nil {
		return err
	}
	var b verifycore.InstanceDAGBundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return err
	}
	if err := verifycore.VerifyInstanceDAGSigned(&b); err != nil {
		return err
	}
	return printJSON(map[string]any{
		"ok":          true,
		"verdict":     "green",
		"shard":       b.Shard,
		"headMmrRoot": b.HeadMMRRoot,
		"vertexCount": len(b.Vertices),
		"edgeCount":   len(b.Edges),
		"issuerPub":   b.IssuerPub,
	})
}

func isLawBookJSONOnDisk(p string) bool {
	if p == "" || !strings.HasSuffix(strings.ToLower(p), ".json") {
		return false
	}
	raw, err := os.ReadFile(p) //nolint:gosec // G304: user-specified CLI artifact path
	if err != nil {
		return false
	}
	return verifycore.IsLawBookJSON(raw)
}

func verifyProofHeaderTokenCLI(tok, expectedPub string, offlineStructural, allowUnanchored bool) error {
	ctx := context.Background()
	bundle, ver, err := verifycore.VerifyProofHeaderToken(ctx, tok, expectedPub, verifycore.AuditVerifyOptions{
		OfflineStructural: offlineStructural,
		AllowUnanchored:   allowUnanchored || offlineStructural,
	})
	if err != nil {
		return err
	}
	shard := ""
	queryAtom := ""
	if bundle != nil && bundle.Adjudication != nil {
		shard = bundle.Adjudication.Shard
		queryAtom = bundle.Adjudication.QueryAtom
	}
	return printJSON(map[string]any{
		"ok":           ver != nil && ver.OK,
		"verdict":      "PROVEN",
		"shard":        shard,
		"queryAtom":    queryAtom,
		"verification": ver,
	})
}

func verifyLawBookJSONFileCLI(p, queryAtom, expectedPub string) error {
	raw, err := os.ReadFile(p) //nolint:gosec // G304: user-specified CLI artifact path
	if err != nil {
		return err
	}
	if strings.TrimSpace(queryAtom) != "" {
		rep, rErr := verifycore.ReplayQueryAgainstLawBookJSON(raw, queryAtom, expectedPub)
		if rErr != nil {
			return rErr
		}
		return printJSON(rep)
	}
	res, err := verifycore.VerifyLawBookJSON(raw, expectedPub)
	if err != nil {
		code := verifycore.ClassifyRefusalCode(err.Error())
		return cliExitError{
			Code: verifycore.ExitCodeForRefusal(code),
			Msg:  fmt.Sprintf("%s: %v", code, err),
		}
	}
	return printJSON(res)
}

func isBundleJSONFileOnDisk(p string) bool {
	if p == "" || !strings.HasSuffix(strings.ToLower(p), ".json") {
		return false
	}
	raw, err := os.ReadFile(p) //nolint:gosec // G304: user-specified CLI artifact path
	if err != nil {
		return false
	}
	return memrepo.IsMemoryPacketBytes(raw)
}

func verifyBundleJSONFileCLI(filePath, netFlag string, offlineStructural, asJSON bool) error {
	netName := strings.TrimSpace(netFlag)
	if netName == "" {
		netName = envOr("NEKTAR_NETWORK", "main")
	}
	raw, err := os.ReadFile(filepath.Clean(filePath)) //nolint:gosec // G304: user-specified CLI bundle path
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tracker, memoryMode, err := buildVerifyTracker(netName, offlineStructural)
	if err != nil {
		return err
	}
	_, dagRep, dErr := memrepo.VerifyMemoryPacketStream(ctx, strings.NewReader(string(raw)), memrepo.PacketVerifyOpts{
		Tracker:              tracker,
		MemoryMode:           offlineStructural || memoryMode,
		AllowMissingExternal: true,
	})
	if dErr != nil {
		return dErr
	}
	if asJSON {
		if err := printJSON(dagRep); err != nil {
			return err
		}
	} else {
		fmt.Printf("ok=%v reason=%s\n", dagRep.OK, dagRep.Reason)
	}
	if !dagRep.OK {
		code := verifycore.ClassifyRefusalCode(dagRep.Reason)
		return cliExitError{
			Code:   verifycore.ExitCodeForRefusal(code),
			Msg:    fmt.Sprintf("%s: %s", code, dagRep.Reason),
			Silent: true,
		}
	}
	return nil
}

func verifyReceiptCLI(tok, dataDir, netName string, offline bool) error {
	if info, ok := detectDaemon(dataDir, netName); ok && info != nil {
		return verifyReceiptViaLiveDaemon(info, tok, dataDir, netName, offline)
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, netName, dataDir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	res, err := rt.mem.VerifyReceipt(ctx, tok)
	if err != nil || (res != nil && !res.OK) {
		if compOut, ok := tryVerifyTokenViaCompanion(tok, netName); ok && verifyResultOK(compOut) {
			return printJSON(compOut)
		}
		if err != nil {
			return err
		}
	}
	return printJSON(res)
}

func verifyReceiptViaLiveDaemon(info *server.DaemonInfo, tok, dataDir, netName string, offline bool) error {
	reqBody := map[string]any{"token": tok}
	if offline {
		reqBody["offline"] = true
	}
	out, err := callLiveAPI(info, http.MethodPost, "/v1/verify", reqBody)
	used := info
	explicitScope := strings.TrimSpace(dataDir) != "" || strings.TrimSpace(netName) != ""
	allLive := detectAllLiveDaemons()
	if !explicitScope && (err != nil || !verifyResultOK(out)) {
		if altOut, altUsed, ok := verifyReceiptOnSiblingDaemons(allLive, info.URL, tok, offline); ok {
			out, err, used = altOut, nil, altUsed
		} else if compOut, okComp := tryVerifyTokenViaCompanion(tok, netName); okComp && verifyResultOK(compOut) {
			return printJSON(compOut)
		}
	}
	if err != nil {
		return err
	}
	annotateVerifyReceiptDaemons(out, used, allLive)
	return printJSON(out)
}

func verifyReceiptOnSiblingDaemons(allLive []*server.DaemonInfo, skipURL, tok string, offline bool) (any, *server.DaemonInfo, bool) {
	normSkip := strings.TrimRight(skipURL, "/")
	reqBody := map[string]any{"token": tok}
	if offline {
		reqBody["offline"] = true
	}
	for _, alt := range allLive {
		if alt == nil || strings.EqualFold(strings.TrimRight(alt.URL, "/"), normSkip) {
			continue
		}
		altOut, altErr := callLiveAPI(alt, http.MethodPost, "/v1/verify", reqBody)
		if altErr == nil && verifyResultOK(altOut) {
			return altOut, alt, true
		}
	}
	return nil, nil, false
}

func annotateVerifyReceiptDaemons(out any, used *server.DaemonInfo, allLive []*server.DaemonInfo) {
	m, isMap := out.(map[string]any)
	if !isMap || used == nil {
		return
	}
	m["verifiedBy"] = map[string]any{
		"network":   used.Network,
		"daemonUrl": used.URL,
		"dataDir":   used.DataDir,
	}
	normUsed := strings.TrimRight(used.URL, "/")
	var others []map[string]any
	for _, d := range allLive {
		if d == nil || strings.EqualFold(strings.TrimRight(d.URL, "/"), normUsed) {
			continue
		}
		others = append(others, map[string]any{
			"network":   d.Network,
			"daemonUrl": d.URL,
			"dataDir":   d.DataDir,
		})
	}
	if len(others) > 0 {
		m["otherRunningDaemons"] = others
	}
}

func verifyResultOK(raw any) bool {
	m, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	v, _ := m["ok"].(bool)
	return v
}

func isAuditBundleFileOnDisk(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	cleanPath := filepath.Clean(p)
	st, err := os.Stat(cleanPath) //nolint:gosec // CLI argument path intentionally inspected by operator
	if err != nil || st.IsDir() || st.Size() == 0 || st.Size() > 16<<20 {
		return false
	}
	if !strings.HasSuffix(strings.ToLower(cleanPath), ".json") {
		return false
	}
	raw, err := os.ReadFile(cleanPath) //nolint:gosec // CLI argument path intentionally read by operator
	if err != nil {
		return false
	}
	var probe struct {
		ReceiptToken string          `json:"receiptToken"`
		BundleHash   string          `json:"bundleHash"`
		Receipt      json.RawMessage `json:"receipt"`
	}
	if json.Unmarshal(raw, &probe) != nil {
		return false
	}
	return probe.ReceiptToken != "" || probe.BundleHash != "" || len(probe.Receipt) > 2
}

func verifyAuditBundleFileCLI(filePath, netFlag string, offlineStructural, allowUnanchored bool, trustedDAGRoot string, asJSON bool) error {
	raw, err := os.ReadFile(filepath.Clean(filePath)) //nolint:gosec // CLI user-supplied receipt bundle path
	if err != nil {
		return err
	}
	var bundle judge.AuditBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return fmt.Errorf("parse proof JSON (%s): %w", filePath, err)
	}
	explicitNet := strings.TrimSpace(netFlag)
	netName := explicitNet
	if netName == "" {
		netName = strings.TrimSpace(os.Getenv("NEKTAR_NETWORK"))
	}
	if netName == "" {
		netName = strings.TrimSpace(bundle.Receipt.Network)
	}
	if netName == "" {
		netName = strings.TrimSpace(bundle.Network)
	}
	if netName == "" {
		netName = "main"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tracker, memoryMode, err := buildVerifyTracker(netName, offlineStructural)
	if err != nil {
		return err
	}
	ver, err := judge.VerifyAuditBundle(ctx, &bundle, judge.AuditVerifyOptions{
		Tracker:              tracker,
		OfflineStructural:    memoryMode,
		AllowUnanchored:      allowUnanchored || offlineStructural || strings.EqualFold(netName, "memory"),
		ExpectedNetwork:      explicitNet,
		TrustedPolicyDAGRoot: strings.TrimSpace(trustedDAGRoot),
	})
	if err != nil {
		return err
	}
	if asJSON {
		if err := printJSON(ver); err != nil {
			return err
		}
	} else {
		printAuditBundleHumanVerdict(filePath, &bundle, ver)
	}
	if !ver.OK {
		code := ver.RefusalCode
		if code == "" {
			code = verifycore.ClassifyRefusalCode(ver.Reason)
		}
		return cliExitError{
			Code:   verifycore.ExitCodeForRefusal(code),
			Msg:    fmt.Sprintf("%s: %s", code, ver.Reason),
			Silent: true,
		}
	}
	return nil
}

func printAuditBundleHumanVerdict(filePath string, bundle *judge.AuditBundle, ver *judge.AuditBundleVerification) {
	if !ver.OK {
		code := ver.RefusalCode
		if code == "" {
			code = verifycore.ClassifyRefusalCode(ver.Reason)
		}
		fmt.Printf("✗ %s — %s\n", code, filePath)
		fmt.Printf("  Reason:  %s\n", ver.Reason)
		return
	}
	effNet := strings.TrimSpace(bundle.Receipt.Network)
	if effNet == "" {
		effNet = strings.TrimSpace(bundle.Network)
	}
	badge := "VERIFIED (MINED BSV SPV)"
	switch {
	case ver.CitationsDraft > 0:
		badge = "VERIFIED (SIGNED DRAFT — UNANCHORED)"
	case ver.CitationsBroadcast > 0:
		badge = "VERIFIED (BROADCAST — SPV INPUT ANCESTRY CONFIRMED)"
	case strings.EqualFold(effNet, "memory"):
		badge = "VERIFIED (LOCAL MEMORY CHAIN)"
	}
	fmt.Printf("✓ %s — %s\n", badge, filePath)
	if effNet != "" {
		fmt.Printf("  Network:    %s\n", effNet)
	}
	if bundle.Receipt.IssuerPub != "" {
		fmt.Printf("  Issuer:     %s\n", bundle.Receipt.IssuerPub)
	}
	if strings.TrimSpace(bundle.Receipt.Answer) != "" {
		fmt.Printf("  Answer:     %s\n", strings.TrimSpace(bundle.Receipt.Answer))
	}
	for _, ref := range bundle.Receipt.FragmentRefs {
		key := fmt.Sprintf("%s#%d", ref.Shard, ref.Seq)
		ev, ok := bundle.Citations[key]
		if !ok {
			continue
		}
		anchorDesc := "unanchored signed draft"
		if ev.Proof != nil && ev.Proof.Anchor.TxID != "" {
			if bh := judge.ExtractBlockHeightFromBEEF(ev.Proof.AnchorBEEF); bh > 0 {
				anchorDesc = fmt.Sprintf("tx %s · block #%d", ev.Proof.Anchor.TxID, bh)
			} else {
				anchorDesc = fmt.Sprintf("tx %s · broadcast", ev.Proof.Anchor.TxID)
			}
		}
		quote := strings.TrimSpace(string(ev.Data))
		if len(quote) > 120 {
			quote = quote[:120] + "…"
		}
		fmt.Printf("  Citation:   %s (%s)\n              %q\n", key, anchorDesc, quote)
	}
	if ver.CitationsDraft > 0 {
		fmt.Printf("  Anchor:     unanchored signed draft (not yet anchored to a Bitcoin block)\n")
	}
	if ver.NotBeforeMinHeight > 0 || ver.AnchoredMaxHeight > 0 {
		fmt.Printf("  Time window: after block #%d -> settled block #%d\n", ver.NotBeforeMinHeight, ver.AnchoredMaxHeight)
	}
	fmt.Printf("  Freshness:   UNCHECKED SNAPSHOT (verified as of recorded batch only; pass --check-fresh to verify against latest Overlay Hub tip)\n")
	if ver.LatencyNote != "" {
		fmt.Printf("  Latency:    %s\n", ver.LatencyNote)
	}
	fmt.Printf("  TruthNote:  %s\n", ver.TruthNote)
}

func exportAuditBundleFileCLI(tok, outPath, dataDir, netName string) error {
	if tok == "" {
		return errors.New("verify -export-bundle requires a proof token (-token nektarr1....)")
	}
	ctx := context.Background()
	if info, ok := detectDaemon(dataDir, netName); ok && info != nil {
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/verify/"+url.PathEscape(tok)+"?format=bundle", nil)
		if err != nil {
			return err
		}
		raw, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Clean(outPath), append(raw, '\n'), 0o600); err != nil { //nolint:gosec // CLI user-supplied output path
			return err
		}
		bundleHash := ""
		if m, okM := out.(map[string]any); okM {
			bundleHash, _ = m["bundleHash"].(string)
		}
		return printJSON(map[string]any{"ok": true, "out": outPath, "bundleHash": bundleHash})
	}
	rt, err := openRuntime(ctx, netName, dataDir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	bundle, err := rt.mem.ExportAuditBundleWithOpts(ctx, tok, judge.ExportAuditOptions{
		AutoAnchorLaw:   true,
		AllowUnanchored: true,
	})
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Clean(outPath), append(raw, '\n'), 0o600); err != nil { //nolint:gosec // CLI user-supplied output path
		return err
	}
	return printJSON(map[string]any{"ok": true, "out": outPath, "bundleHash": bundle.BundleHash})
}

func buildVerifyTracker(netName string, offlineStructural bool) (chaintracker.ChainTracker, bool, error) {
	memoryMode := offlineStructural || strings.EqualFold(strings.TrimSpace(netName), "memory")
	if offlineStructural {
		fmt.Fprintln(os.Stderr, "WARNING: --offline-structural skips witnessed PoW header verification; anchors are NOT verified against chain headers")
		return nil, true, nil
	}
	if memoryMode {
		return nil, true, nil
	}
	safeClient := sysutil.SafeHTTPClientForNetwork(netName, 12*time.Second)
	explicitHeaders := firstNonEmptyCLI(os.Getenv("NEKTAR_HEADERS_SOURCE"), os.Getenv("NEKTAR_HEADER_SOURCES"))
	if explicitHeaders == "" {
		if bh, tip, ok := chain.DiscoverLocalBHeaderd(context.Background(), netName, safeClient); ok {
			fmt.Fprintf(os.Stderr, "nektar verify: using local bheaderd at %s (tip #%d)\n", bh.BaseURL, tip.Height)
			return bh, false, nil
		}
	}
	headerSpec := firstNonEmptyCLI(explicitHeaders, chain.DefaultHeaderSources(netName))
	chainSpec := strings.TrimSpace(os.Getenv("NEKTAR_CHAIN_SPEC"))
	if chainSpec == "" {
		if strings.EqualFold(strings.TrimSpace(netName), "main") {
			chainSpec = "woc:main"
		} else {
			chainSpec = "woc:test"
		}
	}
	settleSpec := strings.TrimSpace(os.Getenv("NEKTAR_SETTLE_SPEC"))
	wt, wErr := chain.NewWitnessedTrackerFromSpec(netName, headerSpec, chainSpec, settleSpec, safeClient)
	if wErr != nil {
		return nil, false, fmt.Errorf("init witnessed header tracker for %s: %w (pass --offline-structural for structural-only check)", netName, wErr)
	}
	return wt, false, nil
}
