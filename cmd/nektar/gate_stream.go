package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/glasswall"
)

type gateStreamDecision struct {
	Action  string `json:"action"`
	Message string `json:"message,omitempty"`
	Receipt string `json:"receipt,omitempty"`
	Cached  bool   `json:"cached,omitempty"`
}

type cachedGateDecision struct {
	dec       gateStreamDecision
	expiresAt time.Time
}

// detectGateGitBranch reads the active Git branch from .git/HEAD by walking ancestors from cwd,
// using zero subprocess calls and os.OpenRoot to stay G703/sandbox safe.
func detectGateGitBranch(cwd string) string {
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		dir, _ = os.Getwd()
	}
	dir = filepath.Clean(dir)
	for i := 0; i < 16 && dir != "" && dir != "." && dir != string(filepath.Separator); i++ {
		if branch, found := readGitBranchInDir(dir); found {
			return branch
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func readGitBranchInDir(dir string) (string, bool) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", false
	}
	defer func() { _ = root.Close() }()

	info, err := root.Stat(".git")
	if err != nil {
		return "", false
	}
	headDir := filepath.Join(dir, ".git")
	if !info.IsDir() {
		rawPtr, rErr := root.ReadFile(".git")
		if rErr != nil {
			return "", true
		}
		gd, ok := strings.CutPrefix(strings.TrimSpace(string(rawPtr)), "gitdir:")
		if !ok {
			return "", true
		}
		gd = strings.TrimSpace(gd)
		if !filepath.IsAbs(gd) {
			gd = filepath.Join(dir, gd)
		}
		headDir = gd
	}
	headRoot, err := os.OpenRoot(filepath.Clean(headDir))
	if err != nil {
		return "", true
	}
	defer func() { _ = headRoot.Close() }()

	rawHead, hErr := headRoot.ReadFile("HEAD")
	if hErr != nil {
		return "", true
	}
	headText := strings.TrimSpace(string(rawHead))
	if after, ok := strings.CutPrefix(headText, "ref: refs/heads/"); ok {
		return strings.TrimSpace(after), true
	}
	return resolveDetachedGitBranch(headRoot, headText), true
}

func resolveDetachedGitBranch(headRoot *os.Root, headSHA string) string {
	for _, rebaseFile := range []string{"rebase-merge/head-name", "rebase-apply/head-name"} {
		if raw, err := headRoot.ReadFile(rebaseFile); err == nil {
			if after, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "refs/heads/"); ok && strings.TrimSpace(after) != "" {
				return strings.TrimSpace(after)
			}
		}
	}
	if !isHex40(headSHA) {
		return ""
	}
	if b := matchBranchRefsDir(headRoot, "refs/heads", "", strings.ToLower(headSHA), 0); b != "" {
		return b
	}
	return matchBranchInPackedRefs(headRoot, strings.ToLower(headSHA))
}

func isHex40(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < 40; i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func matchBranchRefsDir(headRoot *os.Root, relDir, prefix, wantSHA string, depth int) string {
	if depth > 3 {
		return ""
	}
	f, err := headRoot.Open(relDir)
	if err != nil {
		return ""
	}
	entries, rErr := f.ReadDir(128)
	_ = f.Close()
	if rErr != nil && len(entries) == 0 {
		return ""
	}
	for _, ent := range entries {
		name := ent.Name()
		subRel := relDir + "/" + name
		subPref := name
		if prefix != "" {
			subPref = prefix + "/" + name
		}
		if ent.IsDir() {
			if b := matchBranchRefsDir(headRoot, subRel, subPref, wantSHA, depth+1); b != "" {
				return b
			}
			continue
		}
		if raw, fErr := headRoot.ReadFile(subRel); fErr == nil && strings.EqualFold(strings.TrimSpace(string(raw)), wantSHA) {
			return subPref
		}
	}
	return ""
}

func matchBranchInPackedRefs(headRoot *os.Root, wantSHA string) string {
	raw, err := headRoot.ReadFile("packed-refs")
	if err != nil {
		return ""
	}
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || line[0] == '#' || line[0] == '^' {
			continue
		}
		sha, refName, ok := strings.Cut(line, " ")
		if !ok || !strings.EqualFold(strings.TrimSpace(sha), wantSHA) {
			continue
		}
		if branch, okB := strings.CutPrefix(strings.TrimSpace(refName), "refs/heads/"); okB && branch != "" {
			return branch
		}
	}
	return ""
}

func gateStreamCacheKey(credMod int64, server, shard, mode string, act normalizedGateAction) string {
	branch := detectGateGitBranch(act.CWD)
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s",
		credMod, server, shard, mode, act.Harness, branch, act.ToolClass, act.RawTool, act.Target,
		strings.Join(act.ExtraTargets, "\x00"), act.ILangMode, act.ILangJudge)
	return hex.EncodeToString(h.Sum(nil))
}

func writeGateStreamLine(bw *bufio.Writer, d gateStreamDecision) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if _, err := bw.Write(b); err != nil {
		return err
	}
	if err := bw.WriteByte('\n'); err != nil {
		return err
	}
	return bw.Flush()
}

type gateStreamWorker struct {
	clientFlag     string
	mode           string
	modeExplicit   bool
	effCred        string
	effID          string
	serverOverride string
	ledgerOverride string
	cacheTTL       time.Duration
	hc             *http.Client
	cache          *lru.Cache[string, cachedGateDecision]

	bundle     *AgentCredentialBundle
	af         *authhttp.AuthFetch
	credModSec int64
	targetSrv  string
	targetSh   string
}

func (w *gateStreamWorker) ensureSession(ctx context.Context, forceReload bool) error {
	var curMod int64
	cleanCred := filepath.Clean(w.effCred)
	if fi, err := os.Stat(cleanCred); err == nil { // #nosec G703 -- cleanCred is the operator-configured local credential path
		curMod = fi.ModTime().UnixNano()
	}
	if !forceReload && w.bundle != nil && w.af != nil && curMod == w.credModSec && w.targetSrv != "" {
		return nil
	}
	b, pw, err := loadAgentCredential(ctx, cleanCred, w.effID)
	if err != nil {
		w.bundle = nil
		w.af = nil
		return fmt.Errorf("credential error (fail-closed): %w", err)
	}
	srv := firstNonEmptyStr(w.serverOverride, b.ServerURL)
	if srv == "" {
		if info, ok := detectDaemon("", ""); ok && info != nil {
			srv = info.URL
		}
	}
	if srv == "" {
		w.bundle = nil
		w.af = nil
		return fmt.Errorf("no Judge server URL configured (fail-closed)")
	}
	w.bundle = b
	w.credModSec = curMod
	w.targetSrv = srv
	w.targetSh = firstNonEmptyStr(w.ledgerOverride, b.Shard, "default")
	ensureLocalGateDaemonPrewarmed(ctx, srv)
	w.af = authhttp.New(pw, authhttp.WithHttpClient(w.hc), authhttp.WithoutLogging())
	if w.cache != nil {
		w.cache.Purge()
	}
	return nil
}

func (w *gateStreamWorker) mapVerdict(ctx context.Context, res gateJudgeOutcome) gateStreamDecision {
	act := res.effAct
	switch res.verdict {
	case "PROVEN":
		return gateStreamDecision{Action: "allow", Message: fmt.Sprintf("PROVEN (%s on %s)", act.ToolClass, w.targetSh), Receipt: res.receiptToken}
	case "DENIED":
		if res.approvalRequired {
			msg := cli.ResolveGateApprovalRequired(ctx, cli.GateStrictBlockInfo{
				Agent: act.Harness, PrincipalPub: w.bundle.PrincipalPubHex, Space: w.targetSh,
				ToolClass: act.ToolClass, Target: act.Target, TargetServer: w.targetSrv,
				ContextAttrs: buildGateContextAttrs(act, ""), AuthFetch: w.af,
			})
			return gateStreamDecision{Action: "block", Message: msg, Receipt: res.receiptToken}
		}
		return gateStreamDecision{Action: "block", Message: fmt.Sprintf("DENIED by Rules %q for %s(%q)", w.targetSh, act.ToolClass, act.Target), Receipt: res.receiptToken}
	case "UNPROVABLE":
		if res.approvedOnce {
			return gateStreamDecision{Action: "allow", Message: fmt.Sprintf("Allowed once by operator approval (%s) — UNPROVABLE under Rules", res.errMsg), Receipt: res.receiptToken}
		}
		allow, msg := cli.ResolveGateUnprovable(ctx, cli.GateStrictBlockInfo{Agent: act.Harness, PrincipalPub: w.bundle.PrincipalPubHex, Space: w.targetSh, ToolClass: act.ToolClass, Target: act.Target, TargetServer: w.targetSrv, CLIMode: w.mode, CLIExplicit: w.modeExplicit, AuthFetch: w.af})
		action := "block"
		if allow {
			action = "allow"
		}
		return gateStreamDecision{Action: action, Message: msg, Receipt: res.receiptToken}
	default:
		return gateStreamDecision{Action: "block", Message: fmt.Sprintf("unexpected Judge verdict %q (fail-closed)", res.verdict), Receipt: res.receiptToken}
	}
}

func (w *gateStreamWorker) evaluateRaw(raw []byte) gateStreamDecision {
	var payload gateHookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return gateStreamDecision{
			Action:  "block",
			Message: fmt.Sprintf("malformed PreToolUse JSON (fail-closed): %v", err),
		}
	}
	act := normalizeGatePayload(w.clientFlag, payload)

	// Self-protection fence and --freeze edit-scope lock ALWAYS run fresh before any cache or network call.
	if blocked, reason := isSelfProtectedGateTarget(act, w.effCred, w.effID); blocked {
		return gateStreamDecision{Action: "block", Message: reason}
	}
	if blocked, reason := checkGateFreezeViolation(act); blocked {
		return gateStreamDecision{Action: "block", Message: reason}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := w.ensureSession(ctx, false); err != nil {
		return gateStreamDecision{Action: "block", Message: err.Error()}
	}
	if blocked, reason := isSelfProtectedGateTarget(act, w.effCred, firstNonEmptyStr(w.effID, w.bundle.IdentityPath)); blocked {
		return gateStreamDecision{Action: "block", Message: reason}
	}

	var cKey string
	liveMode := glasswall.ModeStrict
	if gwCfg, cfgErr := cli.FetchLiveGlassWallConfig(ctx, w.targetSrv, w.af); cfgErr == nil {
		liveMode = glasswall.ResolveEffectiveModeForAction(gwCfg, glasswall.ActionModeRequest{
			Agent:       act.Harness,
			Space:       w.targetSh,
			ToolClass:   act.ToolClass,
			Target:      act.Target,
			CLIFallback: w.mode,
			CLIExplicit: w.modeExplicit,
		})
	}
	for _, sub := range act.SubActions {
		if glasswall.IsCrownJewelAction(sub.ToolClass, sub.Target) {
			liveMode = glasswall.ModeStrict
			break
		}
	}
	if w.cacheTTL > 0 && w.cache != nil {
		cKey = gateStreamCacheKey(w.credModSec, w.targetSrv, w.targetSh, liveMode, act)
		if hit, ok := w.cache.Get(cKey); ok && time.Now().Before(hit.expiresAt) {
			d := hit.dec
			d.Cached = true
			return d
		}
	}

	res := evaluateGateJudgeWithAST(ctx, w.bundle, w.af, w.targetSrv, w.targetSh, act)
	if !res.approvedOnce && res.errMsg != "" && strings.HasPrefix(res.errMsg, "Judge unreachable") {
		_ = tryAutoStartLocalGateDaemon(ctx, w.targetSrv)
		if rErr := w.ensureSession(ctx, true); rErr == nil {
			res = evaluateGateJudgeWithAST(ctx, w.bundle, w.af, w.targetSrv, w.targetSh, act)
		}
	}
	if !res.approvedOnce && res.errMsg != "" {
		return gateStreamDecision{Action: "block", Message: res.errMsg}
	}

	dec := w.mapVerdict(ctx, res)
	if w.cache != nil && dec.Action == "allow" {
		// State-changing allowed actions advance multi-hop chains; invalidate prior cached allow decisions.
		w.cache.Purge()
	}
	if !res.approvedOnce && !res.approvalRequired && w.cacheTTL > 0 && w.cache != nil && cKey != "" {
		w.cache.Add(cKey, cachedGateDecision{dec: dec, expiresAt: time.Now().Add(w.cacheTTL)})
	}
	return dec
}

type gateStreamConfig struct {
	ClientFlag     string
	Mode           string
	ModeExplicit   bool
	EffCred        string
	EffID          string
	ServerOverride string
	LedgerOverride string
	CacheTTL       time.Duration
}

// runGateStream executes a persistent newline-delimited JSONL PreToolUse gate worker over
// stdin/stdout. It keeps ONE keep-alive HTTP client + ONE BRC-104 AuthFetch session across the
// host session (eliminating per-call process startup and 2-RTT /.well-known/auth handshakes)
// plus a bounded short-TTL LRU decision cache, while remaining 100% fail-closed on any error.
func runGateStream(cfg gateStreamConfig, stdin io.Reader, stdout io.Writer) error {
	bw := bufio.NewWriterSize(stdout, 16*1024)
	sc := bufio.NewScanner(stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)

	cache, _ := lru.New[string, cachedGateDecision](256)
	w := &gateStreamWorker{
		clientFlag:     cfg.ClientFlag,
		mode:           cfg.Mode,
		modeExplicit:   cfg.ModeExplicit,
		effCred:        cfg.EffCred,
		effID:          cfg.EffID,
		serverOverride: cfg.ServerOverride,
		ledgerOverride: cfg.LedgerOverride,
		cacheTTL:       cfg.CacheTTL,
		cache:          cache,
		hc: &http.Client{
			Timeout: 15 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        8,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     90 * time.Second,
				DisableCompression:  true,
			},
		},
	}

	for sc.Scan() {
		raw := bytes.TrimSpace(bytes.TrimPrefix(sc.Bytes(), []byte{0xEF, 0xBB, 0xBF}))
		if len(raw) == 0 {
			continue
		}
		_ = writeGateStreamLine(bw, w.evaluateRaw(raw))
	}
	return sc.Err()
}
