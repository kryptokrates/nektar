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

func gateStreamCacheKey(credMod int64, server, shard, mode string, act normalizedGateAction) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|%s|%s|%s|%s|%s|%s|%s|%s|%s",
		credMod, server, shard, mode, act.ToolClass, act.RawTool, act.Target,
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

func (w *gateStreamWorker) mapVerdict(ctx context.Context, act normalizedGateAction, verdict, rcptTok, escID string, approvedOnce bool) gateStreamDecision {
	switch verdict {
	case "PROVEN":
		return gateStreamDecision{Action: "allow", Message: fmt.Sprintf("PROVEN (%s on %s)", act.ToolClass, w.targetSh), Receipt: rcptTok}
	case "DENIED":
		return gateStreamDecision{Action: "block", Message: fmt.Sprintf("DENIED by Rules %q for %s(%q)", w.targetSh, act.ToolClass, act.Target), Receipt: rcptTok}
	case "UNPROVABLE":
		if approvedOnce {
			return gateStreamDecision{Action: "allow", Message: fmt.Sprintf("Allowed once by operator approval (%s) — UNPROVABLE under Rules", escID), Receipt: rcptTok}
		}
		allow, msg := cli.ResolveGateUnprovable(ctx, cli.GateStrictBlockInfo{Agent: act.Harness, PrincipalPub: w.bundle.PrincipalPubHex, Space: w.targetSh, ToolClass: act.ToolClass, Target: act.Target, TargetServer: w.targetSrv, CLIMode: w.mode, CLIExplicit: w.modeExplicit, AuthFetch: w.af})
		action := "block"
		if allow {
			action = "allow"
		}
		return gateStreamDecision{Action: action, Message: msg, Receipt: rcptTok}
	default:
		return gateStreamDecision{Action: "block", Message: fmt.Sprintf("unexpected Judge verdict %q (fail-closed)", verdict), Receipt: rcptTok}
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

	dec := w.mapVerdict(ctx, res.effAct, res.verdict, res.receiptToken, res.errMsg, res.approvedOnce)
	if !res.approvedOnce && w.cacheTTL > 0 && w.cache != nil && cKey != "" {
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
