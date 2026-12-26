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
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/connprobe"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/pkg/proofgate"
)

func cmdGateSnippet(args []string) error {
	fs := flag.NewFlagSet("gate snippet", flag.ContinueOnError)
	client := fs.String("client", "claude", "Target harness: claude | cursor | codex | gemini | hermes")
	credPath := fs.String("credential", defaultOutOfWorkspaceCredPath("coding-agent"), "Path to out-of-workspace agent .cred.json (0600)")
	mode := fs.String("mode", "strict", "Gate mode: strict (default fail-closed) | guardrail")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c := strings.ToLower(strings.TrimSpace(*client))
	cmdStr := fmt.Sprintf("nektar gate -client %s -mode %s -credential %q", c, strings.ToLower(strings.TrimSpace(*mode)), *credPath)
	var cfg any
	switch c {
	case "cursor":
		cfg = map[string]any{
			"version": 1,
			"hooks": map[string]any{
				"preToolUse":           []map[string]any{{"command": cmdStr}},
				"beforeShellExecution": []map[string]any{{"command": cmdStr}},
			},
		}
	case "gemini":
		cfg = map[string]any{
			"hooks": map[string]any{
				"BeforeTool": []map[string]any{{
					"matcher": ".*",
					"hooks":   []map[string]any{{"type": "command", "command": cmdStr}},
				}},
			},
		}
	case "hermes":
		hookCmd := fmt.Sprintf("nektar hook --client hermes -mode %s -credential %q", strings.ToLower(strings.TrimSpace(*mode)), *credPath)
		cfg = map[string]any{
			"hooks": map[string]any{
				"pre_tool_call": []map[string]any{{
					"command":     hookCmd,
					"fail_closed": strings.EqualFold(strings.TrimSpace(*mode), "strict"),
					"timeout":     10,
				}},
				"pre_llm_call": []map[string]any{{
					"command": hookCmd,
					"timeout": 5,
				}},
				"post_tool_call": []map[string]any{{
					"command": hookCmd,
					"timeout": 10,
				}},
			},
		}
	case "claude", "codex":
		cfg = map[string]any{
			"hooks": map[string]any{
				"PreToolUse": []map[string]any{{
					"matcher": ".*",
					"hooks":   []map[string]any{{"type": "command", "command": cmdStr}},
				}},
			},
		}
	default:
		return fmt.Errorf("unsupported -client %q (expected claude|cursor|codex|gemini|hermes)", *client)
	}
	starterPolicyRules := []string{
		`permit(P, A, R) :- requested_action(P, A, R), level_ok(P, R), !forbid(P, A, R).`,
	}
	soulILang := ""
	if soulPack, pErr := ilangpack.GetPack("soul_baseline"); pErr == nil && soulPack != nil {
		starterPolicyRules = append(starterPolicyRules, soulPack.PolicyDAGRules...)
		soulILang = soulPack.ILangSource
	}
	return printPrettyJSON(map[string]any{
		"client":            c,
		"credentialPath":    *credPath,
		"hookConfig":        cfg,
		"starterL0Rules":    starterPolicyRules,
		"soulBaselineILang": soulILang,
		"securityReminder":  "Store agent.identity.json and agent.cred.json outside the agent's working repository (0600).",
	})
}

func cmdGateProxy(args []string) error {
	fs := flag.NewFlagSet("gate proxy", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:18480", "Listen address for proof-gated reverse proxy")
	upstream := fs.String("upstream", "", "Upstream HTTP API URL to protect (e.g. http://127.0.0.1:9000)")
	issuer := fs.String("issuer", "", "Pinned 66-hex compressed secp256k1 Judge public key (required)")
	shard := fs.String("space", "", "Optional pinned Space name (holds the Rules)")
	fs.StringVar(shard, "shard", "", "Alias for -space")
	predicate := fs.String("predicate", "allow_http_request", "Required head predicate of PROVEN queryAtom (blocks arbitrary-predicate substitution)")
	maxAge := fs.Duration("max-age", proofgate.DefaultMaxAge, "Maximum signed Transition.TimestampMS age")
	requireAnchored := fs.Bool("require-anchored", false, "Require BSV SPV anchor inside proof bundle")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*upstream) == "" || strings.TrimSpace(*issuer) == "" {
		return errors.New("usage: nektar gate proxy -upstream <url> -issuer <66hexIssuerPub> [-listen 127.0.0.1:18480] [-space <space>] [-predicate allow_http_request]")
	}
	if strings.TrimSpace(*predicate) == "" {
		return errors.New("nektar gate proxy requires non-empty -predicate to prevent arbitrary-proof substitution")
	}
	u, err := url.Parse(strings.TrimSpace(*upstream))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("invalid -upstream URL %q", *upstream)
	}
	handler := proofgate.NewReverseProxy(u, proofgate.Config{
		ExpectedIssuerPubHex:  *issuer,
		ExpectedShard:         *shard,
		ExpectedPredicate:     *predicate,
		MaxAge:                *maxAge,
		RequireAnchored:       *requireAnchored,
		DisableRequestBinding: false, // locked mandatory on standalone proxy!
	})
	srv := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	fmt.Fprintf(os.Stderr, "nektar gate proxy listening on %s -> %s (issuer=%s predicate=%s requestBinding=mandatory)\n",
		*listen, u.String(), *issuer, *predicate)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func cmdGateACP(args []string) error {
	cfg, err := cli.ParseACPGateFlags(args, os.Stderr)
	if err != nil {
		return err
	}
	effCred := strings.TrimSpace(cfg.CredentialPath)
	if effCred == "" {
		effCred = resolveDefaultGateCredentialPath(detectGateHarness(cfg.ClientFlag, gateHookPayload{}))
	}
	worker := &gateStreamWorker{
		clientFlag:     cfg.ClientFlag,
		mode:           cfg.Mode,
		modeExplicit:   cfg.ModeExplicit,
		effCred:        effCred,
		effID:          strings.TrimSpace(cfg.IdentityPath),
		serverOverride: strings.TrimSpace(cfg.ServerURL),
		ledgerOverride: strings.TrimSpace(cfg.Space),
		hc:             &http.Client{Timeout: 15 * time.Second},
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cli.RunGateACP(ctx, cfg, os.Stdin, os.Stdout, os.Stderr, func(_ context.Context, _ cli.ACPGateConfig, preToolJSON []byte) cli.ACPGateDecision {
		dec := worker.evaluateRaw(preToolJSON)
		allow := dec.Action == "allow"
		recordGateTrigger(cfg.ClientFlag, allow, dec.Message, dec.Receipt)
		return cli.ACPGateDecision{Allow: allow, Message: dec.Message, Receipt: dec.Receipt}
	})
}

func cmdACP(args []string) error {
	cfg, listOnly, err := cli.ParseTopLevelACPFlags(args, os.Stderr, nil)
	if err != nil {
		return err
	}
	if listOnly {
		_, _ = fmt.Print(cli.FormatACPProviderList(cli.DiscoverACPProviders(nil)))
		return nil
	}
	selfExe, _ := os.Executable()
	cfg.NektarExe = selfExe
	cfg.PrefetchContextFn = func(cwd, promptText string) string {
		compURL, compTok := resolveLiveCompanionURLAndToken()
		return cli.PrefetchACPContextHTTP(compURL, compTok, cfg.ClientFlag, cwd, promptText)
	}
	cfg.PrepareFallbackFn = func(clientID string) {
		if selfExe != "" {
			connprobe.EnsureAndPinClients("", selfExe, findLocalMemoryCompanionBinary(selfExe), clientID, true)
		}
		_, credPath := resolveLocalGateIdentityAndCredPaths()
		syncGateHooksAcrossClients("", "guardrail", defaultProtectShard, credPath, []string{clientID}, false)
	}

	effCred := strings.TrimSpace(cfg.CredentialPath)
	if effCred == "" {
		effCred = resolveDefaultGateCredentialPath(detectGateHarness(cfg.ClientFlag, gateHookPayload{}))
	}
	worker := &gateStreamWorker{
		clientFlag:     cfg.ClientFlag,
		mode:           cfg.Mode,
		modeExplicit:   cfg.ModeExplicit,
		effCred:        effCred,
		effID:          strings.TrimSpace(cfg.IdentityPath),
		serverOverride: strings.TrimSpace(cfg.ServerURL),
		ledgerOverride: strings.TrimSpace(cfg.Space),
		hc:             &http.Client{Timeout: 15 * time.Second},
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cli.RunGateACP(ctx, cfg, os.Stdin, os.Stdout, os.Stderr, func(_ context.Context, _ cli.ACPGateConfig, preToolJSON []byte) cli.ACPGateDecision {
		if worker.ledgerOverride == "" {
			var probe struct {
				CWD string `json:"cwd"`
			}
			_ = json.Unmarshal(preToolJSON, &probe)
			worker.ledgerOverride = resolveHookWorkspaceSpace(probe.CWD)
		}
		dec := worker.evaluateRaw(preToolJSON)
		allow := dec.Action == "allow"
		recordGateTrigger(cfg.ClientFlag, allow, dec.Message, dec.Receipt)
		return cli.ACPGateDecision{Allow: allow, Message: dec.Message, Receipt: dec.Receipt}
	})
}
