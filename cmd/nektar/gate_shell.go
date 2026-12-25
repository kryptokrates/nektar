package main

import (
	"context"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/shellcanon"
)

// enrichShellGateActionWithAST decomposes shell tool commands through internal/shellcanon
// (mvdan.cc/sh/v3 POSIX/Bash AST + PowerShell + inline Python/Node analyzers) so flag aliases,
// quote splitting, global flags, compound commands, redirects (`> .env`), file dumps (`cat ~/.ssh/id_rsa`),
// and remote/eval pipes (`curl ... | bash`, `eval`) cannot bypass L0 safety boundaries.
func enrichShellGateActionWithAST(act *normalizedGateAction) {
	if act == nil || act.ToolClass != "shell" || strings.TrimSpace(act.RawTarget) == "" {
		return
	}
	analysis := shellcanon.Analyze(act.RawTarget)
	if len(analysis.SubActions) == 0 {
		return
	}

	var subs []normalizedGateAction
	for _, sa := range analysis.SubActions {
		switch sa.ToolClass {
		case "file_read", "file_write":
			canonPath := canonicalizeGatePath(sa.Canonical)
			rawPath := cleanGatePathNoSymlinks(sa.Canonical)
			if canonPath == "" {
				canonPath = sa.Canonical
			}
			act.ExtraTargets = append(act.ExtraTargets, canonPath)
			if rawPath != "" && rawPath != canonPath {
				act.ExtraTargets = append(act.ExtraTargets, rawPath)
			}
			verb := sa.Verb
			if verb == "" {
				verb = ilangcore.MapToolActionToVerb(sa.ToolClass, canonPath)
			}
			subs = append(subs, normalizedGateAction{
				Harness:    act.Harness,
				EventName:  act.EventName,
				ToolClass:  sa.ToolClass,
				RawTool:    act.RawTool,
				Target:     canonPath,
				RawTarget:  sa.Canonical,
				ILangVerb:  verb,
				ILangMode:  act.ILangMode,
				ILangJudge: act.ILangJudge,
			})
		case "network":
			verb := sa.Verb
			if verb == "" {
				verb = "SEND"
			}
			act.ExtraTargets = append(act.ExtraTargets, sa.Canonical)
			subs = append(subs, normalizedGateAction{
				Harness:    act.Harness,
				EventName:  act.EventName,
				ToolClass:  "network",
				RawTool:    act.RawTool,
				Target:     sa.Canonical,
				RawTarget:  sa.Raw,
				ILangVerb:  verb,
				ILangMode:  act.ILangMode,
				ILangJudge: act.ILangJudge,
			})
		case "shell":
			verb := sa.Verb
			if verb == "" {
				verb = ilangcore.MapToolActionToVerb("shell", sa.Canonical)
			}
			act.ExtraTargets = append(act.ExtraTargets, sa.Canonical)
			subs = append(subs, normalizedGateAction{
				Harness:    act.Harness,
				EventName:  act.EventName,
				ToolClass:  "shell",
				RawTool:    act.RawTool,
				Target:     sa.Canonical,
				RawTarget:  sa.Raw,
				ILangVerb:  verb,
				ILangMode:  act.ILangMode,
				ILangJudge: act.ILangJudge,
			})
		}
	}

	// If the command has risk tags (e.g. `git push -f`, `rm -fr`, `| bash`, `eval`, `sudo`),
	// promote the canonicalized representation onto act.Target so single-command checks hit L0 in 1 RTT.
	if len(analysis.RiskTags) > 0 && analysis.PrimaryCanonical != "" {
		act.Target = analysis.PrimaryCanonical
		act.ILangVerb = ilangcore.MapToolActionToVerb(firstNonEmptyStr(act.RawTool, act.ToolClass), act.Target)
	}
	act.SubActions = subs
}

type gateJudgeOutcome struct {
	verdict          string
	receiptToken     string
	errMsg           string
	approvedOnce     bool
	approvalRequired bool
	effAct           normalizedGateAction
}

func buildGateContextAttrs(act normalizedGateAction, effVerb string) map[string]string {
	if effVerb == "" {
		effVerb = firstNonEmptyStr(act.ILangVerb, ilangcore.MapToolActionToVerb(act.ToolClass, act.Target))
	}
	ctxAttrs := map[string]string{
		"gate_harness":    firstNonEmptyStr(ilangpack.NormalizeAgentName(act.Harness), act.Harness),
		"gate_tool_name":  act.RawTool,
		"gate_tool_class": act.ToolClass,
		"gate_target":     act.Target,
		"ilang_verb":      effVerb,
	}
	if cwd := strings.TrimSpace(act.CWD); cwd != "" {
		ctxAttrs["gate_cwd"] = cwd
	}
	if branch := detectGateGitBranch(act.CWD); branch != "" {
		ctxAttrs["gate_git_branch"] = branch
	}
	return ctxAttrs
}

func extractLawSourceFragmentRef(step *reasoning.DerivationStep) string {
	if step == nil {
		return ""
	}
	for _, p := range step.Premises {
		if strings.HasPrefix(p.Atom, "law_source_fragment(") {
			if parsed, ok := reasoning.ParseGroundFact(p.Atom); ok && len(parsed.Args) >= 2 {
				sp := strings.Trim(parsed.Args[0].String(), `"`)
				seq := strings.TrimSpace(parsed.Args[1].String())
				if sp != "" && seq != "" {
					return sp + "#" + seq
				}
			}
		}
		if sub := extractLawSourceFragmentRef(p.Step); sub != "" {
			return sub
		}
	}
	return ""
}

// evaluateGateJudgeWithAST evaluates the primary action and every AST-extracted sub-action
// (compound commands, pipeline stages, redirects, file reads, inline script payloads).
// Strictest outcome governs: error > DENIED > unapproved UNPROVABLE (crown-jewel preferred) > Allow Once UNPROVABLE > PROVEN.
func evaluateGateJudgeWithAST(
	ctx context.Context,
	bundle *AgentCredentialBundle,
	af *authhttp.AuthFetch,
	targetServer, targetShard string,
	act normalizedGateAction,
) gateJudgeOutcome {
	out := gateJudgeOutcome{effAct: act}
	out.verdict, out.receiptToken, out.errMsg, out.approvedOnce, out.approvalRequired = queryGateJudge(ctx, bundle, af, targetServer, targetShard, act)
	if (!out.approvedOnce && out.errMsg != "") || out.verdict == "DENIED" {
		out.approvedOnce = false
		return out
	}
	for _, sub := range act.SubActions {
		if sub.ToolClass == act.ToolClass && sub.Target == act.Target {
			continue
		}
		subVerdict, subRcpt, subErr, subOnce, subAppReq := queryGateJudge(ctx, bundle, af, targetServer, targetShard, sub)
		if !subOnce && subErr != "" {
			return gateJudgeOutcome{verdict: subVerdict, receiptToken: subRcpt, errMsg: subErr, approvalRequired: subAppReq, effAct: sub}
		}
		if subVerdict == "DENIED" {
			return gateJudgeOutcome{verdict: "DENIED", receiptToken: subRcpt, errMsg: subErr, approvalRequired: subAppReq, effAct: sub}
		}
		if subVerdict == "UNPROVABLE" && !subOnce {
			if out.verdict != "UNPROVABLE" || out.approvedOnce || glasswall.IsCrownJewelAction(sub.ToolClass, sub.Target) {
				out.effAct = sub
			}
			out.verdict, out.receiptToken, out.errMsg, out.approvedOnce = "UNPROVABLE", subRcpt, "", false
		} else if out.verdict == "PROVEN" && subVerdict == "UNPROVABLE" && subOnce {
			out.verdict, out.receiptToken, out.errMsg, out.approvedOnce, out.effAct = "UNPROVABLE", subRcpt, subErr, true, sub
		}
	}
	return out
}

// canonicalLocalGateDaemonNetwork returns ("main"|"testnet", true) ONLY for the default local loopback
// Nektar Rules daemon URLs (:18420 main / :18430 testnet). Ephemeral test ports and remote URLs return false
// so fail-closed tests and remote Judge configurations never trigger unintended local daemon spawns.
func canonicalLocalGateDaemonNetwork(targetServer string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(targetServer))
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return "", false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return "", false
	}
	switch u.Port() {
	case "18420":
		return "main", true
	case "18430":
		return "testnet", true
	default:
		return "", false
	}
}

// ensureLocalGateDaemonPrewarmed performs a fast 120ms loopback TCP probe on canonical local Judge
// ports (:18420 / :18430) and auto-starts the background daemon BEFORE authhttp wastes 2s on a
// Windows TCP connectex timeout when the daemon was stopped or rebooted.
func ensureLocalGateDaemonPrewarmed(ctx context.Context, targetServer string) {
	if _, ok := canonicalLocalGateDaemonNetwork(targetServer); !ok {
		return
	}
	u, err := url.Parse(strings.TrimSpace(targetServer))
	if err != nil || u.Host == "" {
		return
	}
	dialer := net.Dialer{Timeout: 120 * time.Millisecond}
	conn, dErr := dialer.DialContext(ctx, "tcp", u.Host) //nolint:gosec // G704: canonical local loopback port verified by canonicalLocalGateDaemonNetwork above
	if dErr == nil {
		_ = conn.Close()
		return
	}
	_ = tryAutoStartLocalGateDaemon(ctx, targetServer)
}

// tryAutoStartLocalGateDaemon transparently revives the local loopback Rules daemon when a host harness
// (e.g. Hermes, Claude Code, Cursor) hits `Judge unreachable` after a reboot or daemon exit.
// Still fails closed if the local daemon cannot start or authenticate.
func tryAutoStartLocalGateDaemon(ctx context.Context, targetServer string) bool {
	if strings.TrimSpace(os.Getenv("NEKTAR_NO_AUTOSTART")) == "1" {
		return false
	}
	if len(os.Args) > 0 {
		lowArg0 := strings.ToLower(os.Args[0])
		if strings.HasSuffix(lowArg0, ".test") || strings.HasSuffix(lowArg0, ".test.exe") {
			return false
		}
	}
	netName, ok := canonicalLocalGateDaemonNetwork(targetServer)
	if !ok {
		return false
	}
	startCtx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	info, err := ensureBackgroundDaemon(startCtx, backgroundDaemonOpts{
		Network: netName,
		Quiet:   true,
	})
	return err == nil && info != nil
}
