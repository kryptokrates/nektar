package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
)

const (
	defaultProtectShard    = "safety"
	localGateAgentBaseName = "local-gate"
)

func resolveLocalGateIdentityAndCredPaths() (idPath, credPath string) {
	return resolveLocalGateIdentityAndCredPathsForHome("")
}

func resolveLocalGateIdentityAndCredPathsForHome(homeOverride string) (idPath, credPath string) {
	dir := resolveLocalCredsDirForHome(homeOverride)
	if dir == "" {
		return defaultOutOfWorkspaceCredPath(localGateAgentBaseName + ".identity"), defaultOutOfWorkspaceCredPath(localGateAgentBaseName)
	}
	return filepath.Join(dir, localGateAgentBaseName+".identity.json"), filepath.Join(dir, localGateAgentBaseName+".cred.json")
}

func ensureLocalGateIdentity(idPath string, mainnet bool) (string, error) {
	if err := os.MkdirAll(filepath.Dir(idPath), 0o700); err != nil {
		return "", err
	}
	if _, statErr := os.Stat(idPath); statErr == nil {
		if _, pubHex, oErr := wallet.OpenAgentProtoWallet(idPath); oErr == nil && pubHex != "" {
			return pubHex, nil
		}
	}
	pubHex, err := wallet.CreateAgentIdentityFile(idPath, mainnet)
	if err != nil {
		return "", err
	}
	_ = core.HardenSecretFileACL(idPath)
	return pubHex, nil
}

func callLiveAPIInto(ctx context.Context, info *server.DaemonInfo, method, path string, body any, dst any) error {
	out, err := callLiveAPIWithContext(ctx, info, method, path, body)
	if err != nil {
		return err
	}
	if dst == nil {
		return nil
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

type protectOptions struct {
	PackID     string
	Params     map[string]string
	Shard      string
	Mode       string
	Lang       string
	Network    string
	DataDir    string
	Home       string
	Targets    []string
	NoHooks    bool
	NoDaemon   bool
	QuietPrint bool
	AsJSON     bool
}

type protectSummary struct {
	OK            bool                   `json:"ok"`
	Shard         string                 `json:"shard"`
	PackID        string                 `json:"packId"`
	PackLabel     string                 `json:"packLabel"`
	Mode          string                 `json:"mode"`
	PolicyRoot    string                 `json:"policyRoot"`
	RuleCount     int                    `json:"ruleCount"`
	CredPath      string                 `json:"credentialPath"`
	ServerURL     string                 `json:"serverUrl,omitempty"`
	TestsPassed   bool                   `json:"allTestsPassed"`
	RequireVerify bool                   `json:"requireVerify,omitempty"`
	TDD           bool                   `json:"tdd,omitempty"`
	FreezePaths   []string               `json:"freezePaths,omitempty"`
	PackResult    *judge.ApplyPackResult `json:"packResult,omitempty"`
	Clients       []gateHookClientResult `json:"clients,omitempty"`
}

func executeProtect(ctx context.Context, opts protectOptions) (*protectSummary, error) {
	shard := strings.TrimSpace(opts.Shard)
	if shard == "" {
		shard = defaultProtectShard
	}
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = "guardrail"
	}
	lang := strings.TrimSpace(opts.Lang)
	if lang == "" {
		lang = "en"
	}
	effNet := resolveEffectiveNetworkForDir(opts.Network, opts.DataDir)
	idPath, credPath := resolveLocalGateIdentityAndCredPathsForHome(opts.Home)
	agentPub, err := ensureLocalGateIdentity(idPath, effNet == "main")
	if err != nil {
		return nil, fmt.Errorf("initialize local gate identity: %w", err)
	}

	safeAtoms := []string{
		fmt.Sprintf(`allow_tool(%q, "shell", "git status")`, agentPub),
		fmt.Sprintf(`allow_tool(%q, "shell", "go test ./...")`, agentPub),
	}

	var packRes judge.ApplyPackResult
	var kr *lattice.KeyRing
	var serverURL string

	var info *server.DaemonInfo
	useInProcess := false
	if existing, ok := detectDaemon(opts.DataDir, effNet); ok && existing != nil {
		info = existing
	} else if effNet == "memory" || opts.NoDaemon || (strings.TrimSpace(opts.DataDir) != "" && os.Getenv("NEKTAR_ISOLATED_DAEMON") == "1") {
		useInProcess = true
	} else {
		startedInfo, sErr := ensureBackgroundDaemon(ctx, backgroundDaemonOpts{
			Network: effNet,
			DataDir: opts.DataDir,
			Quiet:   true,
		})
		if sErr != nil {
			return nil, sErr
		}
		info = startedInfo
		if exe, eErr := os.Executable(); eErr == nil {
			_ = ensureMemoryCompanionDaemon(ctx, exe, info, backgroundDaemonOpts{
				Network: effNet,
				DataDir: opts.DataDir,
				Quiet:   true,
			}, false)
		}
	}

	if useInProcess {
		rt, rErr := openRuntime(ctx, effNet, opts.DataDir, "")
		if rErr != nil {
			return nil, rErr
		}
		defer rt.closeFn()

		res, pErr := rt.mem.ApplyParameterizedPack(ctx, judge.ApplyPackInput{
			Shard:            shard,
			PackID:           opts.PackID,
			Params:           opts.Params,
			Lang:             lang,
			SeedStarterRules: true,
			RunSelfTests:     true,
		})
		if pErr != nil {
			return nil, pErr
		}
		packRes = *res
		_, _ = rt.mem.AssertFact(ctx, judge.AssertFactInput{
			Shard:      shard,
			Tier:       25,
			Domain:     "general",
			Path:       "facts/local_gate_safe.mg",
			Atoms:      safeAtoms,
			Annotation: "Baseline safe developer commands for local PreToolUse verification",
		})
		issued, kErr := rt.mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
			PrincipalPubHex: agentPub,
			Grants: []lattice.KeyRingGrantRequest{{
				Shard:          shard,
				MinEpoch:       1,
				MaxEpoch:       defaultReconcileEpochHorizon,
				AllowedTiers:   []int{0, 25},
				AllowedDomains: []string{"general", "default"},
			}},
		})
		if kErr != nil {
			return nil, kErr
		}
		kr = issued
		serverURL = core.DefaultDaemonURLForNetwork(rt.mem.Chain().Network())
		syncCompanionHermesCredential(ctx, rt.mem, nil, opts.Home, effNet, serverURL, shard)
	} else {
		serverURL = strings.TrimRight(info.URL, "/")
		err = callLiveAPIInto(ctx, info, http.MethodPost, "/v1/ilang/packs/"+opts.PackID+"/apply", map[string]any{
			"shard":            shard,
			"params":           opts.Params,
			"lang":             lang,
			"seedStarterRules": true,
			"runSelfTests":     true,
		}, &packRes)
		if err != nil {
			return nil, err
		}
		_ = callLiveAPIInto(ctx, info, http.MethodPost, "/v1/lawbook/"+shard+"/facts", judge.AssertFactInput{
			Shard:      shard,
			Tier:       25,
			Domain:     "general",
			Path:       "facts/local_gate_safe.mg",
			Atoms:      safeAtoms,
			Annotation: "Baseline safe developer commands for local PreToolUse verification",
		}, nil)

		var krResp struct {
			*lattice.KeyRing
		}
		err = callLiveAPIInto(ctx, info, http.MethodPost, "/v1/clearances", map[string]any{
			"label":           "Local Safety Shield",
			"principalPubHex": agentPub,
			"grants": []lattice.KeyRingGrantRequest{{
				Shard:          shard,
				MinEpoch:       1,
				MaxEpoch:       defaultReconcileEpochHorizon,
				AllowedTiers:   []int{0, 25},
				AllowedDomains: []string{"general", "default"},
			}},
		}, &krResp)
		if err != nil {
			return nil, err
		}
		kr = krResp.KeyRing
		syncCompanionHermesCredential(ctx, nil, info, opts.Home, effNet, serverURL, shard)
	}

	absID, _ := filepath.Abs(idPath)
	bundle := &AgentCredentialBundle{
		Version:         1,
		ServerURL:       serverURL,
		Shard:           shard,
		IssuerPubHex:    kr.IssuerPubHex,
		PrincipalPubHex: agentPub,
		ClearanceRoot:   kr.ClearanceRoot,
		IdentityPath:    absID,
		KeyRing:         kr,
	}
	if err := writeCredentialBundleAtomic(credPath, bundle); err != nil {
		return nil, fmt.Errorf("write local gate credential: %w", err)
	}
	_ = core.HardenSecretFileACL(credPath)

	var clients []gateHookClientResult
	if !opts.NoHooks {
		home := resolveProtectHome(opts.Home)
		clients = syncGateHooksAcrossClients(home, mode, shard, credPath, opts.Targets, false)
	}

	return &protectSummary{
		OK:          true,
		Shard:       shard,
		PackID:      packRes.Pack.ID,
		PackLabel:   packRes.Pack.Label,
		Mode:        mode,
		PolicyRoot:  packRes.PolicyRoot,
		RuleCount:   packRes.RuleCount,
		CredPath:    credPath,
		ServerURL:   serverURL,
		TestsPassed: packRes.AllTestsPassed,
		PackResult:  &packRes,
		Clients:     clients,
	}, nil
}

func syncCompanionHermesCredential(
	ctx context.Context,
	inProcMem *judge.Service,
	info *server.DaemonInfo,
	homeOverride, effNet, serverURL, shard string,
) {
	credsDir := resolveLocalCredsDirForHome(homeOverride)
	if credsDir == "" {
		return
	}
	hermesIDPath := filepath.Join(credsDir, "hermes.identity.json")
	hermesCredPath := filepath.Join(credsDir, "hermes.cred.json")
	if _, err := os.Stat(hermesIDPath); err != nil {
		if _, cErr := os.Stat(hermesCredPath); cErr != nil {
			return
		}
	}
	hermesPub, err := ensureLocalGateIdentity(hermesIDPath, effNet == "main")
	if err != nil || hermesPub == "" {
		return
	}
	shards := appendPrevHermesShard([]string{shard}, hermesCredPath)
	grants := make([]lattice.KeyRingGrantRequest, 0, len(shards))
	for _, sh := range shards {
		grants = append(grants, lattice.KeyRingGrantRequest{
			Shard:          sh,
			MinEpoch:       1,
			MaxEpoch:       defaultReconcileEpochHorizon,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general", "default"},
		})
	}
	var kr *lattice.KeyRing
	if inProcMem != nil {
		kr, _ = inProcMem.IssueKeyRing(ctx, lattice.KeyRingRequest{
			PrincipalPubHex: hermesPub,
			Grants:          grants,
		})
	} else if info != nil {
		var krResp struct {
			*lattice.KeyRing
		}
		if callLiveAPIInto(ctx, info, http.MethodPost, "/v1/clearances", map[string]any{
			"label":           "Hermes Safety Shield",
			"principalPubHex": hermesPub,
			"grants":          grants,
		}, &krResp) == nil {
			kr = krResp.KeyRing
		}
	}
	if kr == nil {
		return
	}
	absID, _ := filepath.Abs(hermesIDPath)
	hBundle := &AgentCredentialBundle{
		Version:         1,
		ServerURL:       serverURL,
		Shard:           shard,
		IssuerPubHex:    kr.IssuerPubHex,
		PrincipalPubHex: hermesPub,
		ClearanceRoot:   kr.ClearanceRoot,
		IdentityPath:    absID,
		KeyRing:         kr,
	}
	if writeCredentialBundleAtomic(hermesCredPath, hBundle) == nil {
		_ = core.HardenSecretFileACL(hermesCredPath)
	}
}

// cmdProtect is the 1-command zero-Datalog Safety Shield: compiles a verified safety pack,
// runs golden PROVEN/DENIED self-tests, mints a local 0600 credential, and wires PreToolUse hooks.
func cmdProtect(args []string) error {
	fs := flag.NewFlagSet("protect", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: nektar protect [flags] [claude|cursor|codex|hermes|gemini]

Arm hard local pre-tool safety rules outside the AI (zero Datalog required):
  nektar protect                      Arm Core Safety Shield (blocks rm -rf, force-push, .env & SSH leaks)
  nektar protect --autopilot          Arm Overnight Cron & Subagent Guard (blocks sudo, curl|sh, config edits)
  nektar protect --web-shield         Arm Browser & Chat Prompt-Injection Shield
  nektar protect --spend-limit 50eur  Arm Spend Guard with automatic cap (sats, eur, usd, chf)
  nektar protect --require-verify     Block Stop completion until code edits pass a post-edit test/build
  nektar protect --tdd                Require touching/running a test before editing production source files
  nektar protect --freeze internal/   Lock file edits to specific directory/file/glob scopes (--unfreeze to clear)
  nektar protect --test "rm -rf /"    Dry-run a command against your live Safety Shield + receipt
  nektar protect --off                Disarm IDE pre-tool safety hooks (keeps memory hooks intact)

Flags:
`)
		fs.PrintDefaults()
	}

	packFlag := fs.String("pack", "", "Safety pack: soul_baseline | overnight_autopilot | web_chat_shield | wallet_spend_guard | community_md_pool")
	autopilot := fs.Bool("autopilot", false, "Shortcut for -pack overnight_autopilot")
	webShield := fs.Bool("web-shield", false, "Shortcut for -pack web_chat_shield")
	spendLimit := fs.String("spend-limit", "", "Arm wallet_spend_guard with automatic cap (e.g. 50eur, 5000sats, 25usd)")
	requireVerify := fs.Bool("require-verify", false, "Enforce verification-before-completion on Stop (zero per-turn prompt token cost)")
	tddMode := fs.Bool("tdd", false, "Enforce smart TDD on PreToolUse (require test first before editing production code; docs/configs bypass)")
	freezeSpec := fs.String("freeze", "", "Comma-separated relative directory/file/glob scopes allowed for file edits (blocks wandering edits outside scope)")
	unfreeze := fs.Bool("unfreeze", false, "Clear active --freeze edit-scope lock without disarming Safety Shield")
	shard := bindLedgerFlag(fs, "Target Rulebook shard")
	strict := fs.Bool("strict", false, "Strict whitelist mode (block UNPROVABLE as well as DENIED)")
	off := fs.Bool("off", false, "Disarm IDE pre-tool safety hooks without touching memory hooks")
	statusOnly := fs.Bool("status", false, "Show current Safety Shield status")
	testTarget := fs.String("test", "", "Test a shell command against the live Safety Shield and print its signed receipt")
	fromFrag := fs.String("from-fragment", "", "Promote Memory Fragment <space>#<seq> directly into an enforced Active Law gate")
	fragTpl := fs.String("template", "auto", "Active Law template for --from-fragment (auto|forbid_cmd|forbid_write|mangle)")
	fragPat := fs.String("target", "", "Optional target pattern or clause for --from-fragment")
	noHooks := fs.Bool("no-hooks", false, "Compile pack and mint credential without modifying IDE hook configs")
	noDaemon := fs.Bool("no-daemon", false, "Apply rules directly without starting background daemon")
	homeFlag := fs.String("home", "", "Home directory override for IDE hook discovery")
	lang := fs.String("lang", "en", "Plain-language explanation locale (en | de)")
	dataDir := fs.String("data-dir", "", "Data directory override")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON")
	getNet := registerNetworkFlags(fs, "")

	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}
	shardVal := strings.TrimSpace(*shard)
	if shardVal == "" || shardVal == "default" {
		shardVal = defaultProtectShard
	}
	home := resolveProtectHome(*homeFlag)

	if *off {
		_, credPath := resolveLocalGateIdentityAndCredPaths()
		removed := syncGateHooksAcrossClients(home, "guardrail", shardVal, credPath, pos, true)
		_ = saveLocalDisciplineConfig(home, localDisciplineConfig{})
		if *asJSON {
			return printJSON(map[string]any{"ok": true, "armed": false, "clients": removed})
		}
		fmt.Printf("✓ Disarmed Nektar pre-tool safety & discipline gates across %d client config(s) (memory hooks untouched).\n", len(removed))
		return nil
	}

	if *unfreeze {
		disc := loadLocalDisciplineConfig(home)
		disc.FreezePaths = nil
		disc.UpdatedAt = time.Now().Unix()
		if dErr := saveLocalDisciplineConfig(home, disc); dErr != nil {
			return dErr
		}
		if *asJSON {
			return printJSON(map[string]any{"ok": true, "freezePaths": []string{}})
		}
		fmt.Println("✓ Cleared edit-scope freeze (Safety Shield remains active).")
		return nil
	}

	if *statusOnly {
		armed := detectArmedGateClients(home)
		_, credPath := resolveLocalGateIdentityAndCredPaths()
		_, credErr := os.Stat(credPath)
		disc := loadLocalDisciplineConfig(home)
		payload := map[string]any{
			"ok":              true,
			"armed":           len(armed) > 0,
			"armedClients":    armed,
			"credentialPath":  credPath,
			"credentialReady": credErr == nil,
			"requireVerify":   disc.RequireVerify,
			"tdd":             disc.TDD,
			"freezePaths":     disc.FreezePaths,
		}
		if *asJSON {
			return printJSON(payload)
		}
		if len(armed) > 0 {
			fmt.Printf("✓ Safety Shield ARMED (%s)\n", strings.Join(armed, ", "))
		} else {
			fmt.Println("• Safety Shield UNARMED — run `nektar protect` to arm baseline pre-tool protection.")
		}
		if disc.RequireVerify || disc.TDD || len(disc.FreezePaths) > 0 {
			fmt.Printf("  Discipline : require-verify=%v · tdd=%v · freeze=%v\n", disc.RequireVerify, disc.TDD, disc.FreezePaths)
		}
		return nil
	}

	if strings.TrimSpace(*testTarget) != "" {
		return runProtectLiveTest(strings.TrimSpace(*testTarget), shardVal, *strict, *dataDir, getNet(), *asJSON)
	}
	if strings.TrimSpace(*fromFrag) != "" {
		effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		compURL := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL"))
		if compURL == "" {
			compURL = "http://" + companionAddrForNetwork(effNet)
		}
		out, fErr := cli.PromoteFragmentViaCompanionHTTP(ctx, compURL, readCompanionBearerToken(effNet), *fromFrag, shardVal, *fragTpl, *fragPat)
		if fErr != nil {
			return fErr
		}
		if *asJSON {
			return printJSON(out)
		}
		fmt.Printf("✓ Armed Active Law gate from fragment %s (%v -> %v)\n", strings.TrimSpace(*fromFrag), out["templateKind"], out["targetPattern"])
		return nil
	}

	selectedPack := strings.TrimSpace(*packFlag)
	params := make(map[string]string)
	switch {
	case strings.TrimSpace(*spendLimit) != "":
		amt, cur, pErr := cli.ParseSpendLimitSpec(*spendLimit)
		if pErr != nil {
			return pErr
		}
		selectedPack = "wallet_spend_guard"
		params["max_amount"] = amt
		params["currency"] = cur
	case *autopilot:
		selectedPack = "overnight_autopilot"
	case *webShield:
		selectedPack = "web_chat_shield"
	case selectedPack == "":
		selectedPack = "soul_baseline"
	}

	mode := "guardrail"
	if *strict {
		mode = "strict"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	sum, err := executeProtect(ctx, protectOptions{
		PackID:   selectedPack,
		Params:   params,
		Shard:    shardVal,
		Mode:     mode,
		Lang:     *lang,
		Network:  getNet(),
		DataDir:  *dataDir,
		Home:     home,
		Targets:  pos,
		NoHooks:  *noHooks,
		NoDaemon: *noDaemon,
		AsJSON:   *asJSON,
	})
	if err != nil {
		return err
	}
	disc := loadLocalDisciplineConfig(home)
	parsedFreeze := parseLocalFreezePaths(*freezeSpec)
	if *requireVerify || *tddMode || len(parsedFreeze) > 0 {
		if *requireVerify {
			disc.RequireVerify = true
		}
		if *tddMode {
			disc.TDD = true
		}
		if len(parsedFreeze) > 0 {
			disc.FreezePaths = parsedFreeze
		}
		disc.UpdatedAt = time.Now().Unix()
		if dErr := saveLocalDisciplineConfig(home, disc); dErr != nil {
			return dErr
		}
	}
	sum.RequireVerify = disc.RequireVerify
	sum.TDD = disc.TDD
	sum.FreezePaths = disc.FreezePaths
	if *asJSON {
		return printJSON(sum)
	}

	fmt.Printf("✓ Safety Shield armed — %s (%s mode · shard %q)\n", sum.PackLabel, sum.Mode, sum.Shard)
	if disc.RequireVerify || disc.TDD || len(disc.FreezePaths) > 0 {
		fmt.Printf("  Discipline : verify-before-stop=%v · smart-tdd=%v · freeze=%v\n", disc.RequireVerify, disc.TDD, disc.FreezePaths)
	}
	if sum.PackResult != nil && strings.TrimSpace(sum.PackResult.Pack.Summary) != "" {
		fmt.Printf("  Protects   : %s\n", sum.PackResult.Pack.Summary)
	}
	if sum.PackResult != nil && len(sum.PackResult.SelfTests) > 0 {
		fmt.Println("  Self-tests : verified locally before activation")
		for _, st := range sum.PackResult.SelfTests {
			mark := "✓"
			if !st.Passed {
				mark = "✗"
			}
			fmt.Printf("    %s %-52s -> %s\n", mark, st.Label, st.Actual)
		}
	}
	if len(sum.Clients) > 0 {
		var labels []string
		for _, c := range sum.Clients {
			if c.Error == "" {
				labels = append(labels, c.Label)
			}
		}
		if len(labels) > 0 {
			fmt.Printf("  Guarded    : %s (pre-tool gate active)\n", strings.Join(labels, ", "))
		}
	}
	fmt.Println("\n  Inspect active rules in plain English : nektar rules")
	fmt.Println("  Test a blocked command live           : nektar protect --test \"git push --force origin main\"")
	return nil
}

func runProtectLiveTest(cmdText, shard string, strict bool, dataDir, netFlag string, asJSON bool) error {
	_, credPath := resolveLocalGateIdentityAndCredPaths()
	if _, err := os.Stat(credPath); err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if _, pErr := executeProtect(ctx, protectOptions{
			PackID:  "soul_baseline",
			Shard:   shard,
			Network: netFlag,
			DataDir: dataDir,
			NoHooks: true,
		}); pErr != nil {
			return fmt.Errorf("auto-initialize Safety Shield for --test: %w", pErr)
		}
	}
	mode := "guardrail"
	if strict {
		mode = "strict"
	}
	payloadBytes, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": cmdText},
	})
	gateArgs := []string{"-client", "hermes", "-mode", mode, "-shard", shard, "-credential", credPath}
	if info, ok := detectDaemon(dataDir, netFlag); ok && info != nil {
		gateArgs = append(gateArgs, "-server", info.URL)
	}
	t0 := time.Now()
	var outBuf, errBuf bytes.Buffer
	gErr := runGatePreToolUse(gateArgs, bytes.NewReader(payloadBytes), &outBuf, &errBuf)
	elapsedMs := time.Since(t0).Milliseconds()

	var resp struct {
		Action  string `json:"action"`
		Verdict string `json:"verdict"`
		Reason  string `json:"reason"`
		Receipt string `json:"receipt"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(outBuf.Bytes(), &resp)
	allowed := gErr == nil && resp.Action == "allow"
	verdict := resp.Verdict
	if verdict == "" {
		if allowed {
			verdict = "ALLOWED"
		} else {
			verdict = "DENIED"
		}
	}
	if asJSON {
		return printJSON(map[string]any{
			"ok":        true,
			"command":   cmdText,
			"allowed":   allowed,
			"verdict":   verdict,
			"elapsedMs": elapsedMs,
			"receipt":   resp.Receipt,
			"message":   firstNonEmptyCLI(resp.Message, resp.Reason, strings.TrimSpace(errBuf.String())),
		})
	}
	if allowed {
		fmt.Printf("✓ %s · %q allowed (%dms)\n", verdict, cmdText, elapsedMs)
	} else {
		var exitErr cliExitError
		if !errors.As(gErr, &exitErr) && gErr != nil {
			return gErr
		}
		fmt.Printf("✗ DENIED outside AI · %q blocked (%dms)\n", cmdText, elapsedMs)
	}
	if resp.Receipt != "" {
		shortTok := resp.Receipt
		if len(shortTok) > 44 {
			shortTok = shortTok[:44] + "..."
		}
		fmt.Printf("  Signed receipt : %s\n", shortTok)
	}
	return nil
}

type localDisciplineConfig struct {
	RequireVerify bool     `json:"requireVerify"`
	TDD           bool     `json:"tdd"`
	FreezePaths   []string `json:"freezePaths,omitempty"`
	UpdatedAt     int64    `json:"updatedAt,omitempty"`
}

func parseLocalFreezePaths(raw string) []string {
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		p := strings.TrimSpace(strings.ReplaceAll(part, "\\", "/"))
		p = strings.TrimPrefix(p, "./")
		p = strings.Trim(p, "/")
		if p != "" {
			dup := false
			for _, ex := range out {
				if strings.EqualFold(ex, p) {
					dup = true
					break
				}
			}
			if !dup {
				out = append(out, p)
			}
		}
	}
	return out
}

func localDisciplineConfigPath(home string) string {
	h := resolveProtectHome(home)
	if h == "" {
		return ""
	}
	return filepath.Join(h, ".nektar", "discipline.json")
}

func loadLocalDisciplineConfig(home string) localDisciplineConfig {
	var cfg localDisciplineConfig
	p := localDisciplineConfigPath(home)
	if p == "" {
		return cfg
	}
	if raw, err := os.ReadFile(filepath.Clean(p)); err == nil { //nolint:gosec // standard ~/.nektar/discipline.json path
		_ = json.Unmarshal(raw, &cfg)
	}
	return cfg
}

func saveLocalDisciplineConfig(home string, cfg localDisciplineConfig) error {
	p := localDisciplineConfigPath(home)
	if p == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Clean(p), append(raw, '\n'), 0o600) //nolint:gosec // standard ~/.nektar/discipline.json path
}

func appendPrevHermesShard(shards []string, hermesCredPath string) []string {
	if len(shards) > 0 && !strings.EqualFold(shards[0], "default") {
		shards = append(shards, "default")
	}
	prevRaw, rErr := os.ReadFile(filepath.Clean(hermesCredPath)) //nolint:gosec // local creds dir
	if rErr != nil {
		return shards
	}
	var prev AgentCredentialBundle
	if json.Unmarshal(prevRaw, &prev) != nil || strings.TrimSpace(prev.Shard) == "" {
		return shards
	}
	for _, s := range shards {
		if strings.EqualFold(s, prev.Shard) {
			return shards
		}
	}
	return append(shards, strings.TrimSpace(prev.Shard))
}
