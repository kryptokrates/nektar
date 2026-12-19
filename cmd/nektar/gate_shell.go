package main

import (
	"context"
	"strings"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar-core/ilangcore"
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

// evaluateGateJudgeWithAST evaluates the primary action and every AST-extracted sub-action
// (compound commands, pipeline stages, redirects, file reads, inline script payloads).
// Primary action governs PROVEN vs UNPROVABLE; ANY DENIED sub-action immediately blocks fail-closed.
func evaluateGateJudgeWithAST(
	ctx context.Context,
	bundle *AgentCredentialBundle,
	af *authhttp.AuthFetch,
	targetServer, targetShard string,
	act normalizedGateAction,
) (verdict, receiptToken, errMsg string) {
	verdict, receiptToken, errMsg = queryGateJudge(ctx, bundle, af, targetServer, targetShard, act)
	if errMsg != "" || verdict == "DENIED" {
		return verdict, receiptToken, errMsg
	}
	for _, sub := range act.SubActions {
		if sub.ToolClass == act.ToolClass && sub.Target == act.Target {
			continue
		}
		subVerdict, subRcpt, subErr := queryGateJudge(ctx, bundle, af, targetServer, targetShard, sub)
		if subErr != "" {
			return "", "", subErr
		}
		if subVerdict == "DENIED" {
			return "DENIED", subRcpt, ""
		}
	}
	return verdict, receiptToken, ""
}
