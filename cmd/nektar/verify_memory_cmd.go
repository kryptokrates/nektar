package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/receipt"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
)

var reEmbeddedReceiptInMD = regexp.MustCompile(`\bnektar[rp]1\.[A-Za-z0-9_-]{20,}`)

type standaloneTrajectoryStepMeta struct {
	NektarTrajectoryV1 bool   `json:"nektarTrajectoryV1"`
	Step               int    `json:"step"`
	Kind               string `json:"kind"`
	Tool               string `json:"tool,omitempty"`
	Target             string `json:"target,omitempty"`
}

type standaloneTrajectoryEndMeta struct {
	NektarTrajectoryEndV1 bool   `json:"nektarTrajectoryEndV1"`
	TotalSteps            int    `json:"totalSteps"`
	LastStepSeq           int    `json:"lastStepSeq"`
	TerminalState         string `json:"terminalState"`
	InterruptionCount     int    `json:"interruptionCount,omitempty"`
}

type standaloneParsedTrajectory struct {
	steps       []standaloneTrajectoryStepMeta
	endMeta     *standaloneTrajectoryEndMeta
	endTraceIdx int
	transitions []protocol.CanonicalTransition
	notesMD     string
}

type standaloneTrajectoryValidation struct {
	edited   map[string]int
	lastEdit int
	lastPass int
}

func readZipTrajectoryEntry(f *zip.File) standaloneParsedTrajectory {
	out := standaloneParsedTrajectory{endTraceIdx: -1}
	if f.UncompressedSize64 > 4<<20 {
		return out
	}
	low := strings.ToLower(f.Name)
	isTrace := strings.HasPrefix(low, "traces/") && strings.HasSuffix(low, ".jsonl")
	isNote := strings.HasPrefix(low, "notes/") && strings.HasSuffix(low, ".md")
	if !isTrace && !isNote {
		return out
	}
	rc, err := f.Open()
	if err != nil {
		return out
	}
	defer func() { _ = rc.Close() }()

	if isNote {
		raw, _ := io.ReadAll(io.LimitReader(rc, 2<<20))
		out.notesMD = string(raw)
		return out
	}
	sc := bufio.NewScanner(io.LimitReader(rc, 4<<20))
	for sc.Scan() {
		var ct protocol.CanonicalTransition
		if json.Unmarshal(sc.Bytes(), &ct) == nil && ct.Version == 1 && ct.Class == core.RecordClassTrace {
			out.transitions = append(out.transitions, ct)
		}
		var row struct {
			Summary string `json:"summary"`
		}
		if json.Unmarshal(sc.Bytes(), &row) != nil || strings.TrimSpace(row.Summary) == "" {
			continue
		}
		var m standaloneTrajectoryStepMeta
		if json.Unmarshal([]byte(row.Summary), &m) == nil && m.NektarTrajectoryV1 {
			out.steps = append(out.steps, m)
			continue
		}
		var em standaloneTrajectoryEndMeta
		if json.Unmarshal([]byte(row.Summary), &em) == nil && em.NektarTrajectoryEndV1 {
			cp := em
			out.endMeta = &cp
			out.endTraceIdx = len(out.transitions) - 1
		}
	}
	return out
}

func extractStandaloneZipTrajectory(zipBytes []byte) (standaloneParsedTrajectory, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return standaloneParsedTrajectory{}, fmt.Errorf("open archive zip: %w", err)
	}
	out := standaloneParsedTrajectory{endTraceIdx: -1}
	var mdBodies []string
	for _, f := range zr.File {
		part := readZipTrajectoryEntry(f)
		baseOff := len(out.transitions)
		out.steps = append(out.steps, part.steps...)
		out.transitions = append(out.transitions, part.transitions...)
		if part.endMeta != nil {
			out.endMeta = part.endMeta
			if part.endTraceIdx >= 0 {
				out.endTraceIdx = baseOff + part.endTraceIdx
			}
		}
		if part.notesMD != "" {
			mdBodies = append(mdBodies, part.notesMD)
		}
	}
	out.notesMD = strings.Join(mdBodies, "\n")
	return out, nil
}

func checkStandaloneTrajectorySteps(steps []standaloneTrajectoryStepMeta) (standaloneTrajectoryValidation, error) {
	out := standaloneTrajectoryValidation{edited: make(map[string]int)}
	prev := 0
	for _, s := range steps {
		if s.Step <= prev {
			return out, fmt.Errorf("trajectory faithfulness failed: non-monotonic step (%d after %d)", s.Step, prev)
		}
		prev = s.Step
		switch s.Kind {
		case "file_edit":
			out.lastEdit = s.Step
			if t := strings.ToLower(strings.TrimSpace(s.Target)); t != "" {
				out.edited[t] = s.Step
			}
		case "verify_pass":
			out.lastPass = s.Step
		}
	}
	return out, nil
}

func hasStandalonePassingClaim(fullMD string) bool {
	if strings.Contains(fullMD, "Practically Verified (Tests Passed)") {
		return true
	}
	for _, cv := range extractMDBackticksAfterPrefix(fullMD, "- **Verification:**") {
		if strings.HasSuffix(strings.ToLower(strings.TrimSpace(cv)), "(pass)") {
			return true
		}
	}
	return false
}

// verifySpaceArchiveTrajectoryFaithfulness checks that a Space `.zip` containing `nektarTrajectoryV1`
// trace steps (`traces/*.jsonl`) is chronologically consistent with the claims in `notes/*.md`.
func validateStandaloneSessionEnd(parsed standaloneParsedTrajectory) error {
	if parsed.endMeta == nil {
		return nil
	}
	if parsed.endTraceIdx >= 0 && parsed.endTraceIdx != len(parsed.transitions)-1 {
		return fmt.Errorf("trajectory faithfulness failed: session_end marker is not the terminal trace")
	}
	lastStep := parsed.steps[len(parsed.steps)-1].Step
	if parsed.endMeta.TotalSteps != len(parsed.steps) || parsed.endMeta.LastStepSeq != lastStep {
		return fmt.Errorf("trajectory faithfulness failed: truncated trajectory (got %d step(s) ending at #%d, session_end declares %d ending at #%d)", len(parsed.steps), lastStep, parsed.endMeta.TotalSteps, parsed.endMeta.LastStepSeq)
	}
	return nil
}

func verifySpaceArchiveTrajectoryFaithfulness(zipBytes []byte, rep *verifycore.ArchiveVerifyReport) error {
	parsed, err := extractStandaloneZipTrajectory(zipBytes)
	if err != nil {
		return err
	}
	if len(parsed.steps) == 0 {
		return nil
	}
	expectedTraces := len(parsed.steps)
	if parsed.endMeta != nil {
		expectedTraces++
	}
	if rep != nil && rep.TracesVerified < expectedTraces {
		return fmt.Errorf("trajectory faithfulness failed: archive verified %d trace(s), expected >= %d signed trajectory step(s)", rep.TracesVerified, expectedTraces)
	}
	if len(parsed.transitions) > 0 {
		if _, cErr := protocol.VerifyCanonicalTransitionChain(parsed.transitions, false); cErr != nil {
			return fmt.Errorf("trajectory faithfulness failed: truncated or broken trace chain: %w", cErr)
		}
	}
	if err := validateStandaloneSessionEnd(parsed); err != nil {
		return err
	}
	steps := parsed.steps
	fullMD := parsed.notesMD
	val, err := checkStandaloneTrajectorySteps(steps)
	if err != nil {
		return err
	}
	for _, cf := range extractMDBackticksAfterPrefix(fullMD, "- **Files Updated:**") {
		if k := strings.ToLower(strings.TrimSpace(cf)); k != "" && val.edited[k] == 0 {
			return fmt.Errorf("trajectory faithfulness failed: claimed file %q missing from signed trajectory", cf)
		}
	}
	if hasStandalonePassingClaim(fullMD) {
		if val.lastPass == 0 {
			return fmt.Errorf("trajectory faithfulness failed: claimed passing verification without signed verify_pass step")
		}
		if val.lastEdit > 0 && val.lastPass <= val.lastEdit {
			return fmt.Errorf("trajectory faithfulness failed: file edited at step %d after last verify_pass at step %d", val.lastEdit, val.lastPass)
		}
	}
	return nil
}

func extractMDBackticksAfterPrefix(md, prefix string) []string {
	var out []string
	for line := range strings.SplitSeq(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		out = append(out, collectBacktickSpans(strings.TrimPrefix(trimmed, prefix))...)
	}
	return out
}

func collectBacktickSpans(rest string) []string {
	var out []string
	for {
		i := strings.IndexByte(rest, '`')
		if i < 0 {
			break
		}
		rest = rest[i+1:]
		j := strings.IndexByte(rest, '`')
		if j < 0 {
			break
		}
		if tok := strings.TrimSpace(rest[:j]); tok != "" {
			out = append(out, tok)
		}
		rest = rest[j+1:]
	}
	return out
}

func isMarkdownFileOnDisk(p string) bool {
	low := strings.ToLower(strings.TrimSpace(p))
	if !strings.HasSuffix(low, ".md") && !strings.HasSuffix(low, ".markdown") {
		return false
	}
	return isExistingRegularFile(filepath.Clean(p))
}

type mdVerifyCLIOpts struct {
	filePath          string
	dataDir           string
	netName           string
	offlineStructural bool
	allowUnanchored   bool
	asJSON            bool
}

func verifyMarkdownPRBlockCLI(filePath, text string, asJSON bool) error {
	rep, err := verifyGitHubPRProofStandalone(context.Background(), text)
	if err != nil {
		return err
	}
	if asJSON {
		if pErr := printJSON(rep); pErr != nil {
			return pErr
		}
		if !rep.OK {
			return cliExitError{Code: 1, Silent: true}
		}
		return nil
	}
	if !rep.OK {
		return fmt.Errorf("markdown PR proof failed verification: %s", rep.Reason)
	}
	fmt.Printf("✓ VERIFIED PR WORK PROOF — %s (signer=%s)\n  %s\n", filePath, rep.SignerPub, rep.TruthNote)
	return nil
}

func verifySingleEmbeddedTokenCLI(tok string, opts mdVerifyCLIOpts) error {
	if strings.HasPrefix(tok, "nektarp1.") {
		_, ver, err := verifycore.VerifyProofHeaderToken(context.Background(), tok, "", verifycore.AuditVerifyOptions{
			OfflineStructural: opts.offlineStructural,
			AllowUnanchored:   opts.allowUnanchored || opts.offlineStructural,
		})
		if err != nil {
			return fmt.Errorf("embedded proof token %s failed verification: %w", tok, err)
		}
		if ver == nil || !ver.OK {
			return fmt.Errorf("embedded proof token %s failed verification", tok)
		}
		return nil
	}
	if err := verifySingleReceiptQuietOrCompanion(tok, opts.dataDir, opts.netName); err != nil {
		return fmt.Errorf("embedded receipt %s failed verification: %w", tok, err)
	}
	return nil
}

func verifyMarkdownArtifactCLI(opts mdVerifyCLIOpts) error {
	raw, err := os.ReadFile(filepath.Clean(opts.filePath)) //nolint:gosec // explicit operator CLI file path
	if err != nil {
		return err
	}
	text := string(raw)
	if strings.Contains(text, ghPRMarkerStart) {
		return verifyMarkdownPRBlockCLI(opts.filePath, text, opts.asJSON)
	}

	tokens := reEmbeddedReceiptInMD.FindAllString(text, -1)
	if len(tokens) == 0 {
		if opts.asJSON {
			return printJSON(map[string]any{
				"ok":        true,
				"kind":      "markdown",
				"verdict":   "none",
				"file":      opts.filePath,
				"reason":    "no embedded nektarr1.* / nektarp1.* tokens or PR proof block found in Markdown file",
				"truthNote": receipt.TruthNote,
			})
		}
		fmt.Printf("• %s: no embedded Nektar receipt or PR proof block found.\n", opts.filePath)
		return nil
	}

	seen := make(map[string]bool)
	verifiedCount := 0
	for _, tok := range tokens {
		if seen[tok] {
			continue
		}
		seen[tok] = true
		if err := verifySingleEmbeddedTokenCLI(tok, opts); err != nil {
			return err
		}
		verifiedCount++
	}
	if opts.asJSON {
		return printJSON(map[string]any{
			"ok":               true,
			"kind":             "markdown",
			"verdict":          "green",
			"file":             opts.filePath,
			"receiptsVerified": verifiedCount,
			"truthNote":        receipt.TruthNote,
		})
	}
	fmt.Printf("✓ VERIFIED MARKDOWN — %s (%d embedded receipt(s) verified)\n  %s\n", opts.filePath, verifiedCount, receipt.TruthNote)
	return nil
}

func verifySingleReceiptQuietOrCompanion(tok, dataDir, netName string) error {
	if info, ok := detectDaemon(dataDir, netName); ok && info != nil {
		if out, err := callLiveAPI(info, http.MethodPost, "/v1/verify", map[string]any{"token": tok}); err == nil && verifyResultOK(out) {
			return nil
		}
	}
	if compOut, ok := tryVerifyTokenViaCompanion(tok, netName); ok && verifyResultOK(compOut) {
		return nil
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, netName, dataDir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	res, err := rt.mem.VerifyReceipt(ctx, tok)
	if err != nil {
		return err
	}
	if !res.OK {
		return fmt.Errorf("%s", res.Reason)
	}
	return nil
}

func tryVerifyTokenViaCompanion(tok, netName string) (map[string]any, bool) {
	selfExe, _ := os.Executable()
	compBin := findLocalMemoryCompanionBinary(selfExe)
	if compBin == "" {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	args := []string{"verify"}
	switch protocol.NormalizeNetwork(netName) {
	case "testnet":
		args = append(args, "-testnet")
	case "memory":
		args = append(args, "-memory-net")
	}
	args = append(args, tok)
	out, err := exec.CommandContext(ctx, compBin, args...).Output() //nolint:gosec // verified co-installed companion
	if err != nil {
		return nil, false
	}
	var parsed map[string]any
	if json.Unmarshal(out, &parsed) != nil {
		return nil, false
	}
	return parsed, true
}

type companionWorkspaceAudit struct {
	OK                       bool   `json:"ok"`
	Verdict                  string `json:"verdict"`
	Space                    string `json:"space"`
	RepoRoot                 string `json:"repoRoot,omitempty"`
	IntegrityOK              bool   `json:"integrityOk"`
	CommitCount              int    `json:"commitCount"`
	MemoryCount              int    `json:"memoryCount"`
	OwnerSignedBlocksChecked int    `json:"ownerSignedBlocksChecked"`
	TrajectoryOK             bool   `json:"trajectoryOk"`
	VerifiedWorkCount        int    `json:"verifiedWorkCount"`
	AgentNoteCount           int    `json:"agentNoteCount"`
	UserNoteCount            int    `json:"userNoteCount"`
	FreshCount               int    `json:"freshCount"`
	TimelessCount            int    `json:"timelessCount"`
	DriftedCount             int    `json:"driftedCount"`
	StaleCount               int    `json:"staleCount"`
	Findings                 []struct {
		Seq          int64    `json:"seq"`
		Title        string   `json:"title"`
		Status       string   `json:"status"`
		DriftedFiles []string `json:"driftedFiles,omitempty"`
		MissingFiles []string `json:"missingFiles,omitempty"`
	} `json:"findings,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func tryFetchLiveCompanionWorkspaceAudit(ctx context.Context, baseURL, effNet, cwd string) (*companionWorkspaceAudit, bool) {
	if !probeCompanionHealth(ctx, baseURL) {
		return nil, false
	}
	home, _ := os.UserHomeDir()
	sub := "main"
	if effNet == "testnet" {
		sub = "test"
	}
	tokBytes, _ := os.ReadFile(filepath.Join(home, ".nektar-memory", sub, "http-token")) //nolint:gosec // standard local companion token path
	reqURL := baseURL + "/v1/verify/workspace?cwd=" + url.QueryEscape(cwd)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, false
	}
	if tok := strings.TrimSpace(string(tokBytes)); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	hc := &http.Client{Timeout: 3 * time.Second}
	resp, err := hc.Do(req) //nolint:gosec // verified loopback companion URL
	if err != nil {
		return nil, false
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	var parsed companionWorkspaceAudit
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &parsed) != nil || parsed.Space == "" {
		return nil, false
	}
	return &parsed, true
}

func fetchCompanionWorkspaceAudit(ctx context.Context, cwd, netName string) (*companionWorkspaceAudit, bool) {
	effNet := resolveEffectiveNetworkForDir(netName, "")
	baseURL := "http://" + companionAddrForNetwork(effNet)
	if live, ok := tryFetchLiveCompanionWorkspaceAudit(ctx, baseURL, effNet, cwd); ok {
		return live, true
	}
	selfExe, _ := os.Executable()
	compBin := findLocalMemoryCompanionBinary(selfExe)
	if compBin == "" {
		return nil, false
	}
	args := []string{"verify", "-workspace", "-json", "-cwd", cwd}
	switch effNet {
	case "testnet":
		args = append(args, "-testnet")
	case "memory":
		args = append(args, "-memory-net")
	}
	raw, err := exec.CommandContext(ctx, compBin, args...).Output() //nolint:gosec // verified co-installed companion
	if err != nil && len(raw) == 0 {
		return nil, false
	}
	var parsed companionWorkspaceAudit
	if json.Unmarshal(raw, &parsed) != nil || parsed.Space == "" {
		return nil, false
	}
	return &parsed, true
}

func runBaselineSafetySelfTestEphemeral(ctx context.Context) (passed, total int, ok bool) {
	db, err := store.Open(":memory:") //nolint:contextcheck // store.Open has no context parameter
	if err != nil {
		return 0, 0, false
	}
	defer func() { _ = db.Close() }() //nolint:contextcheck
	port, err := chain.Open(ctx, chain.Config{Network: "memory"})
	if err != nil {
		return 0, 0, false
	}
	defer func() { _ = port.Close() }()                                                                       //nolint:contextcheck
	svc, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{}) //nolint:contextcheck
	if err != nil {
		return 0, 0, false
	}
	defer func() { _ = svc.Close() }() //nolint:contextcheck

	res, err := svc.ApplyParameterizedPack(ctx, judge.ApplyPackInput{
		Shard:            defaultProtectShard,
		PackID:           "soul_baseline",
		Lang:             "en",
		SeedStarterRules: true,
		RunSelfTests:     true,
	})
	if err != nil || res == nil {
		return 0, 0, false
	}
	for _, st := range res.SelfTests {
		total++
		if st.Passed {
			passed++
		}
	}
	return passed, total, res.AllTestsPassed
}

func printCompanionMemoryPillarsHuman(memAudit *companionWorkspaceAudit) {
	if memAudit.IntegrityOK {
		fmt.Printf("  ✓ [1/4] Cryptographic Integrity : OK (%d memories · %d commits · %d owner signatures verified)\n",
			memAudit.MemoryCount, memAudit.CommitCount, memAudit.OwnerSignedBlocksChecked)
	} else {
		fmt.Printf("  ✗ [1/4] Cryptographic Integrity : FAILED (%s)\n", memAudit.Reason)
	}
	if memAudit.TrajectoryOK {
		fmt.Printf("  ✓ [2/4] Trajectory & Provenance : OK (%d test-verified fixes · %d agent notes · %d user notes)\n",
			memAudit.VerifiedWorkCount, memAudit.AgentNoteCount, memAudit.UserNoteCount)
	} else {
		fmt.Printf("  ✗ [2/4] Trajectory & Provenance : FAILED (%s)\n", memAudit.Reason)
	}
	if memAudit.DriftedCount == 0 && memAudit.StaleCount == 0 {
		fmt.Printf("  ✓ [3/4] Live Code Freshness     : OK (%d fresh · %d timeless · 0 drifted · 0 stale)\n",
			memAudit.FreshCount, memAudit.TimelessCount)
		return
	}
	fmt.Printf("  ⚠ [3/4] Live Code Freshness     : %d fresh · %d drifted · %d stale (deleted files)\n",
		memAudit.FreshCount, memAudit.DriftedCount, memAudit.StaleCount)
	for i, f := range memAudit.Findings {
		if i >= 5 {
			break
		}
		files := append([]string(nil), f.DriftedFiles...)
		files = append(files, f.MissingFiles...)
		fmt.Printf("          • #%d %-7s : %s (%s)\n", f.Seq, f.Status, f.Title, strings.Join(files, ", "))
	}
}

func printWorkspaceAuditHuman(cwd string, memAudit *companionWorkspaceAudit, hasMem, shieldOK bool, passedTests, totalTests int) {
	spaceLabel := "workspace"
	if hasMem && memAudit.Space != "" {
		spaceLabel = memAudit.Space
	}
	fmt.Printf("Nektar Workspace Verification — %s (%s)\n\n", spaceLabel, filepath.ToSlash(cwd))
	if hasMem {
		printCompanionMemoryPillarsHuman(memAudit)
	} else {
		fmt.Println("  • [1-3/4] Workspace Memory      : standalone Judge install (nektar-memory companion not present)")
	}
	if shieldOK {
		fmt.Printf("  ✓ [4/4] Rules Self-Test : OK (soul_baseline · %d/%d PROVEN/DENIED golden checks passed)\n", passedTests, totalTests)
	} else {
		fmt.Printf("  ✗ [4/4] Rules Self-Test : FAILED (%d/%d passed)\n", passedTests, totalTests)
	}
	fmt.Printf("\n  Truth boundary: %s\n", receipt.TruthNote)
}

func verifyWorkspaceAndSafetyCLI(cwdFlag, netName string, strict, asJSON bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cwd := strings.TrimSpace(cwdFlag)
	if cwd == "" {
		cwd, _ = os.Getwd()
	}

	memAudit, hasMem := fetchCompanionWorkspaceAudit(ctx, cwd, netName)
	passedTests, totalTests, shieldOK := runBaselineSafetySelfTestEphemeral(ctx)

	overallOK := shieldOK && (!hasMem || memAudit.OK)
	verdict := "green"
	if !overallOK {
		verdict = "red"
	} else if hasMem && (memAudit.DriftedCount > 0 || memAudit.StaleCount > 0) {
		verdict = "amber"
	}

	if asJSON {
		payload := map[string]any{
			"ok":              overallOK && (!strict || verdict == "green"),
			"kind":            "workspace_audit",
			"verdict":         verdict,
			"cwd":             filepath.ToSlash(cwd),
			"memoryAvailable": hasMem,
			"memory":          memAudit,
			"safetyShield": map[string]any{
				"ok":          shieldOK,
				"packId":      "soul_baseline",
				"testsPassed": passedTests,
				"testsTotal":  totalTests,
			},
			"truthNote": receipt.TruthNote,
		}
		if err := printJSON(payload); err != nil {
			return err
		}
		if !overallOK || (strict && verdict != "green") {
			return cliExitError{Code: 1, Silent: true}
		}
		return nil
	}

	printWorkspaceAuditHuman(cwd, memAudit, hasMem, shieldOK, passedTests, totalTests)
	if !overallOK {
		return fmt.Errorf("workspace verification failed")
	}
	if strict && hasMem && (memAudit.DriftedCount > 0 || memAudit.StaleCount > 0) {
		return fmt.Errorf("workspace verification (--strict): %d drifted and %d stale memory note(s)", memAudit.DriftedCount, memAudit.StaleCount)
	}
	return nil
}
