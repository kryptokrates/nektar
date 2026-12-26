package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/connprobe"
)

func cmdHookUnified(args []string) error {
	return runUnifiedHook(args, os.Stdin, os.Stdout, os.Stderr)
}

func resolveHookWorkspaceSpace(cwd string) string {
	return cli.ResolveWorkspaceSpaceForCWD(cwd)
}

func resolveLiveCompanionURLAndToken() (string, string) {
	compURL := strings.TrimRight(strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL")), "/")
	compTok := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_TOKEN"))
	if compURL != "" {
		return compURL, compTok
	}
	netName := strings.TrimSpace(os.Getenv("NEKTAR_NETWORK"))
	if info, ok := detectDaemon("", netName); ok && info != nil && info.Network != "" {
		netName = info.Network
	}
	baseURL, tok := connprobe.ResolveCompanionEndpoint("", "", netName, "", "")
	if compTok == "" {
		compTok = tok
	}
	return strings.TrimRight(baseURL, "/"), compTok
}

func runUnifiedHook(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) > 0 && strings.EqualFold(args[0], "verify-receipt") {
		return nil
	}
	if len(args) > 0 && strings.EqualFold(args[0], "run") {
		args = args[1:]
	}
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(stderr)
	clientFlag := fs.String("client", "auto", "AI client / harness identifier")
	providerFlag := fs.String("provider", "", "Alias for --client")
	eventFlag := fs.String("event", "", "Optional hook event name override")
	_ = fs.Bool("async", false, "Accepted for Codex async lifecycle hook compatibility")
	credPath := fs.String("credential", os.Getenv("NEKTAR_CREDENTIAL"), "Optional path to agent .cred.json")
	identityOverride := fs.String("identity", os.Getenv("NEKTAR_AGENT_IDENTITY"), "Optional path to agent.identity.json")
	serverOverride := fs.String("server", os.Getenv("NEKTAR_SERVER_URL"), "Optional Judge server URL override")
	spaceOverride := fs.String("space", "", "Optional explicit Rules Space override")
	fs.StringVar(spaceOverride, "ledger", "", "Alias for --space")
	fs.StringVar(spaceOverride, "shard", "", "Alias for --space")
	modeFlag := fs.String("mode", "guardrail", "Fallback posture on UNPROVABLE: guardrail | strict")
	selfTestFlag := fs.Bool("self-test", false, "Verify credential & Judge connection")
	if err := fs.Parse(args); err != nil {
		return err
	}

	rawClient := strings.TrimSpace(*clientFlag)
	if strings.TrimSpace(*providerFlag) != "" && (rawClient == "" || rawClient == "auto") {
		rawClient = strings.TrimSpace(*providerFlag)
	}
	normClient := cli.NormalizeProviderToHarness(rawClient)
	if normClient == "" {
		normClient = "auto"
	}

	mode := strings.ToLower(strings.TrimSpace(*modeFlag))
	if mode != "strict" && mode != "guardrail" {
		return fmt.Errorf("invalid -mode %q (expected guardrail or strict)", *modeFlag)
	}
	modeExplicit, credExplicit := false, strings.TrimSpace(os.Getenv("NEKTAR_CREDENTIAL")) != ""
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "mode":
			modeExplicit = true
		case "credential":
			credExplicit = true
		}
	})

	effCred := strings.TrimSpace(*credPath)
	if effCred == "" {
		effCred = resolveDefaultGateCredentialPath(detectGateHarness(normClient, gateHookPayload{}))
	}
	if *selfTestFlag {
		return runGateSelfTest(effCred, strings.TrimSpace(*identityOverride), strings.TrimSpace(*serverOverride), normClient, stdout)
	}

	rawIn, err := io.ReadAll(io.LimitReader(stdin, 2<<20))
	if err != nil {
		return emitGateDecision(detectGateHarness(normClient, gateHookPayload{}), false, fmt.Sprintf("failed to read hook stdin (fail-closed): %v", err), "", stdout, stderr)
	}
	cleanIn := bytes.TrimSpace(sysutil.StripJSONC(rawIn))
	evName, isPreTool := cli.ClassifyHookEvent(*eventFlag, cleanIn)
	if !isPreTool {
		compURL, compTok := resolveLiveCompanionURLAndToken()
		return cli.ForwardLifecycleHookHTTP(compURL, compTok, detectGateHarness(normClient, gateHookPayload{}), evName, cleanIn, stdout)
	}

	if len(cleanIn) == 0 {
		return emitGateDecision(detectGateHarness(normClient, gateHookPayload{}), false, "empty PreToolUse payload on stdin (fail-closed)", "", stdout, stderr)
	}
	var payload gateHookPayload
	if err := json.Unmarshal(cleanIn, &payload); err != nil {
		return emitGateDecision(detectGateHarness(normClient, gateHookPayload{}), false, fmt.Sprintf("malformed PreToolUse JSON on stdin (fail-closed): %v", err), "", stdout, stderr)
	}
	if payload.HookEventName == "" && strings.TrimSpace(*eventFlag) != "" {
		payload.HookEventName = strings.TrimSpace(*eventFlag)
	}
	act := normalizeGatePayload(normClient, payload)
	effID := strings.TrimSpace(*identityOverride)
	if blocked, reason := isSelfProtectedGateTarget(act, effCred, effID); blocked {
		return emitGateDecision(act.Harness, false, reason, "", stdout, stderr)
	}
	if blocked, reason := checkGateFreezeViolation(act); blocked {
		return emitGateDecision(act.Harness, false, reason, "", stdout, stderr)
	}
	if !credExplicit {
		if _, statErr := os.Stat(effCred); os.IsNotExist(statErr) {
			effCred = resolveDefaultGateCredentialPath(act.Harness)
			if _, statErr2 := os.Stat(effCred); os.IsNotExist(statErr2) && mode == "guardrail" && !modeExplicit {
				pubSrv := strings.TrimSpace(*serverOverride)
				var pubTok string
				if info, ok := detectDaemon("", ""); ok && info != nil {
					if pubSrv == "" {
						pubSrv = info.URL
					}
					pubTok = info.AuthToken
				}
				if pubSrv != "" {
					items := []cli.PublicSafetyItem{{RawTool: act.RawTool, ToolClass: act.ToolClass, Target: act.Target}}
					if strings.TrimSpace(act.RawTarget) != "" && act.RawTarget != act.Target {
						items = append(items, cli.PublicSafetyItem{RawTool: act.RawTool, ToolClass: act.ToolClass, Target: act.RawTarget})
					}
					for _, sub := range act.SubActions {
						items = append(items, cli.PublicSafetyItem{RawTool: sub.RawTool, ToolClass: sub.ToolClass, Target: sub.Target})
					}
					shards := []string{"safety", firstNonEmptyStr(strings.TrimSpace(*spaceOverride), resolveHookWorkspaceSpace(act.CWD))}
					if denied, msg, recTok := cli.EvaluateLoopbackPublicSafetyHTTP(pubSrv, cli.DiscoverLoopbackJudgeTokens(pubSrv, pubTok), shards, act.Harness, items); denied {
						return emitGateDecision(act.Harness, false, msg, recTok, stdout, stderr)
					}
				}
				return emitGateDecision(act.Harness, true, "Guardrail self-protection fence passed", "", stdout, stderr)
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	bundle, pw, err := loadAgentCredential(ctx, effCred, effID)
	if err != nil {
		return emitGateDecision(act.Harness, false, fmt.Sprintf("credential error (fail-closed): %v", err), "", stdout, stderr)
	}
	if blocked, reason := isSelfProtectedGateTarget(act, effCred, firstNonEmptyStr(effID, bundle.IdentityPath)); blocked {
		return emitGateDecision(act.Harness, false, reason, "", stdout, stderr)
	}

	targetServer := firstNonEmptyStr(*serverOverride, bundle.ServerURL)
	if targetServer == "" {
		if info, ok := detectDaemon("", ""); ok && info != nil {
			targetServer = info.URL
		}
	}
	if targetServer == "" {
		return emitGateDecision(act.Harness, false, "no Judge server URL configured (fail-closed)", "", stdout, stderr)
	}
	var cr string
	if bundle.KeyRing != nil {
		cr = bundle.KeyRing.ClearanceRoot
	}
	if !cli.HasWarmLoopbackGateTicket(targetServer, bundle.LoadedCredPath, bundle.PrincipalPubHex, cr) {
		ensureLocalGateDaemonPrewarmed(ctx, targetServer)
	}
	hc := &http.Client{Timeout: 15 * time.Second}
	af := authhttp.New(pw, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())

	evalShard := func(shard string) gateJudgeOutcome {
		r := evaluateGateJudgeWithAST(ctx, bundle, af, targetServer, shard, act)
		if !r.approvedOnce && r.errMsg != "" && strings.HasPrefix(r.errMsg, "Judge unreachable") && tryAutoStartLocalGateDaemon(ctx, targetServer) {
			af = authhttp.New(pw, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())
			r = evaluateGateJudgeWithAST(ctx, bundle, af, targetServer, shard, act)
		}
		return r
	}

	targetShard := strings.TrimSpace(*spaceOverride)
	if targetShard == "" {
		targetShard = resolveHookWorkspaceSpace(act.CWD)
		if safetyShard := strings.TrimSpace(bundle.Shard); safetyShard != "" && !strings.EqualFold(safetyShard, targetShard) {
			sRes := evalShard(safetyShard)
			if !sRes.approvedOnce && sRes.errMsg != "" {
				return emitGateDecision(act.Harness, false, sRes.errMsg, sRes.receiptToken, stdout, stderr)
			}
			if sRes.verdict == "DENIED" {
				if sRes.approvalRequired {
					msg := cli.ResolveGateApprovalRequired(ctx, cli.GateStrictBlockInfo{
						Agent: act.Harness, PrincipalPub: bundle.PrincipalPubHex, Space: safetyShard,
						ToolClass: sRes.effAct.ToolClass, Target: sRes.effAct.Target, TargetServer: targetServer,
						ContextAttrs: buildGateContextAttrs(sRes.effAct, ""), AuthFetch: af,
					})
					return emitGateDecision(act.Harness, false, msg, sRes.receiptToken, stdout, stderr)
				}
				return emitGateDecision(act.Harness, false, fmt.Sprintf("DENIED by Rules %q for %s(%q)", safetyShard, sRes.effAct.ToolClass, sRes.effAct.Target), sRes.receiptToken, stdout, stderr)
			}
		}
	}

	res := evalShard(targetShard)
	if !res.approvedOnce && res.errMsg != "" {
		return emitGateDecision(act.Harness, false, res.errMsg, res.receiptToken, stdout, stderr)
	}
	switch res.verdict {
	case "PROVEN":
		return emitGateDecision(act.Harness, true, fmt.Sprintf("PROVEN (%s on %s)", act.ToolClass, targetShard), res.receiptToken, stdout, stderr)
	case "DENIED":
		if res.approvalRequired {
			msg := cli.ResolveGateApprovalRequired(ctx, cli.GateStrictBlockInfo{
				Agent: act.Harness, PrincipalPub: bundle.PrincipalPubHex, Space: targetShard,
				ToolClass: res.effAct.ToolClass, Target: res.effAct.Target, TargetServer: targetServer,
				ContextAttrs: buildGateContextAttrs(res.effAct, ""), AuthFetch: af,
			})
			return emitGateDecision(act.Harness, false, msg, res.receiptToken, stdout, stderr)
		}
		return emitGateDecision(act.Harness, false, fmt.Sprintf("DENIED by Rules %q for %s(%q)", targetShard, res.effAct.ToolClass, res.effAct.Target), res.receiptToken, stdout, stderr)
	case "UNPROVABLE":
		if res.approvedOnce {
			return emitGateDecision(act.Harness, true, fmt.Sprintf("Allowed once by operator approval (%s) — UNPROVABLE under Rules", res.errMsg), res.receiptToken, stdout, stderr)
		}
		allow, msg := cli.ResolveGateUnprovable(ctx, cli.GateStrictBlockInfo{
			Agent: act.Harness, PrincipalPub: bundle.PrincipalPubHex, Space: targetShard,
			ToolClass: res.effAct.ToolClass, Target: res.effAct.Target, TargetServer: targetServer,
			CLIMode: mode, CLIExplicit: modeExplicit, AuthFetch: af,
		})
		return emitGateDecision(act.Harness, allow, msg, res.receiptToken, stdout, stderr)
	default:
		return emitGateDecision(act.Harness, false, fmt.Sprintf("unexpected Judge verdict %q (fail-closed)", res.verdict), res.receiptToken, stdout, stderr)
	}
}
