package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verdictstore"
)

func cmdAutomaton(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: nektar automaton <deploy|step|halt|get> [flags]")
		return nil
	}
	sub := args[0]
	fs := flag.NewFlagSet("automaton "+sub, flag.ContinueOnError)
	id := fs.String("id", "", "Automaton covenant ID")
	specFile := fs.String("file", "", "Path to JSON request payload (deploySpec or stepSpec)")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ctx := context.Background()
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		return dispatchAutomatonViaLiveDaemon(ctx, info, sub, *id, *specFile)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	switch sub {
	case "get":
		rec, err := rt.mem.GetAutomaton(*id)
		if err != nil {
			return err
		}
		return printPrettyJSON(rec)
	case "halt":
		rec, err := rt.mem.HaltAutomaton(ctx, *id)
		if err != nil {
			return err
		}
		return printPrettyJSON(rec)
	case "deploy":
		raw, err := readCLIInputFile(*specFile)
		if err != nil {
			return err
		}
		var in judge.DeployAutomatonInput
		if err := json.Unmarshal(raw, &in); err != nil {
			return err
		}
		rec, err := rt.mem.DeployAutomaton(ctx, in)
		if err != nil {
			return err
		}
		return printPrettyJSON(rec)
	case "step":
		raw, err := readCLIInputFile(*specFile)
		if err != nil {
			return err
		}
		var in judge.StepAutomatonInput
		if err := json.Unmarshal(raw, &in); err != nil {
			return err
		}
		rec, err := rt.mem.StepAutomatonWithVerdict(ctx, in)
		if err != nil {
			return err
		}
		return printPrettyJSON(rec)
	default:
		return fmt.Errorf("unknown automaton subcommand %q (expected deploy|step|halt|get)", sub)
	}
}

func cmdStore(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		fmt.Println("Usage: nektar store <config|list|submit|endorse|evaluate> [flags]")
		return nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	fs := flag.NewFlagSet("store "+sub, flag.ContinueOnError)
	id := fs.String("id", "", "Community pool submission ID")
	title := fs.String("title", "", "Community Markdown note title")
	authorPub := fs.String("author-pub", "", "Author compressed pubkey hex")
	mdFile := fs.String("file", "", "Path to Markdown file for submission")
	payerPub := fs.String("payer-pub", "", "Endorsing payer compressed pubkey hex")
	payerSig := fs.String("payer-sig", "", "Endorsing payer signature hex")
	paymentBeef := fs.String("payment-beef", "", "Settled SPV AtomicBEEF endorsement payment hex")
	agentID := fs.String("agent", "local-agent", "Agent ID for evaluate")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ctx := context.Background()
	effNet := getNet()
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		return runLiveStoreSubcommand(ctx, info, sub, storeCLIFlags{
			id: *id, title: *title, authorPub: *authorPub, mdFile: *mdFile,
			payerPub: *payerPub, payerSig: *payerSig, paymentBeef: *paymentBeef, agentID: *agentID,
		})
	}
	return runOfflineStoreSubcommand(ctx, effNet, *dataDir, sub, storeCLIFlags{
		id: *id, title: *title, authorPub: *authorPub, mdFile: *mdFile,
		payerPub: *payerPub, payerSig: *payerSig, paymentBeef: *paymentBeef, agentID: *agentID,
	})
}

type storeCLIFlags struct {
	id, title, authorPub, mdFile         string
	payerPub, payerSig, paymentBeef      string
	agentID                              string
}

func runLiveStoreSubcommand(ctx context.Context, info *server.DaemonInfo, sub string, f storeCLIFlags) error {
	switch sub {
	case "config":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/store/config", nil)
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	case "list", "pool-list":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/pool/submissions", nil)
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	case "submit", "pool-submit":
		rawMD, err := readCLIInputFile(f.mdFile)
		if err != nil {
			return err
		}
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/pool/submit", verdictstore.SubmitPoolNoteInput{
			ID: f.id, Title: f.title, AuthorPubHex: f.authorPub, Markdown: string(rawMD),
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	case "endorse", "pool-endorse":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/pool/endorse", verdictstore.EndorsePoolNoteInput{
			SubmissionID: f.id, PayerPubHex: f.payerPub, PayerSigHex: f.payerSig, PaymentBeefHex: f.paymentBeef,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	case "evaluate", "pool-evaluate":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/pool/evaluate", map[string]string{
			"agentId": f.agentID, "submissionId": f.id,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	default:
		return fmt.Errorf("unknown store subcommand %q (expected config|list|submit|endorse|evaluate)", sub)
	}
}

func runOfflineStoreSubcommand(ctx context.Context, effNet, dataDir, sub string, f storeCLIFlags) error {
	rt, err := openRuntime(ctx, effNet, dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	vs, err := verdictstore.New(rt.mem, verdictstore.Config{
		CheckoutHMACSecret: strings.TrimSpace(os.Getenv("NEKTAR_CHECKOUT_HMAC_SECRET")),
	})
	if err != nil {
		return err
	}
	switch sub {
	case "config":
		return printPrettyJSON(vs.ConfigSnapshot())
	case "list", "pool-list":
		return printPrettyJSON(vs.ListCommunityNotes())
	case "submit", "pool-submit":
		rawMD, rErr := readCLIInputFile(f.mdFile)
		if rErr != nil {
			return rErr
		}
		res, sErr := vs.SubmitCommunityNote(ctx, verdictstore.SubmitPoolNoteInput{
			ID: f.id, Title: f.title, AuthorPubHex: f.authorPub, Markdown: string(rawMD),
		})
		if sErr != nil {
			return sErr
		}
		return printPrettyJSON(res)
	case "endorse", "pool-endorse":
		res, eErr := vs.EndorseCommunityNoteWithBSV(ctx, verdictstore.EndorsePoolNoteInput{
			SubmissionID: f.id, PayerPubHex: f.payerPub, PayerSigHex: f.payerSig, PaymentBeefHex: f.paymentBeef,
		})
		if eErr != nil {
			return eErr
		}
		return printPrettyJSON(res)
	case "evaluate", "pool-evaluate":
		res, vErr := vs.EvaluateAndPromoteCommunityNote(ctx, f.agentID, f.id)
		if vErr != nil {
			return vErr
		}
		return printPrettyJSON(res)
	default:
		return fmt.Errorf("unknown store subcommand %q (expected config|list|submit|endorse|evaluate)", sub)
	}
}

func runLiveLedgerInstance(ctx context.Context, info *server.DaemonInfo, shard, predsStr, outPath string) error {
	body := map[string]any{}
	if preds := parseStrCSV(predsStr); len(preds) > 0 {
		body["predicates"] = preds
	}
	out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/lawbook/"+url.PathEscape(shard)+"/instance", body)
	if err != nil {
		return err
	}
	if dest := strings.TrimSpace(outPath); dest != "" {
		raw, mErr := json.MarshalIndent(out, "", "  ")
		if mErr != nil {
			return mErr
		}
		if wErr := os.WriteFile(filepath.Clean(dest), raw, 0o600); wErr != nil { //nolint:gosec // explicit operator CLI output path
			return wErr
		}
	}
	return printPrettyJSON(out)
}

func runLiveLedgerExportZip(ctx context.Context, info *server.DaemonInfo, shard, outPath string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(info.URL, "/")+"/v1/lawbook/"+url.PathEscape(shard)+"/export", nil) //nolint:gosec // verified loopback daemon URL from daemon.json
	if err != nil {
		return err
	}
	if tok := resolveLiveOperatorToken(info); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req) //nolint:gosec // verified loopback daemon URL from daemon.json
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rawZip, rErr := io.ReadAll(resp.Body)
	if rErr != nil {
		return rErr
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("export lawbook %q failed (HTTP %d): %s", shard, resp.StatusCode, strings.TrimSpace(string(rawZip)))
	}
	dest := strings.TrimSpace(outPath)
	if dest == "" {
		dest = fmt.Sprintf("nektar-lawbook-%s.zip", shard)
	}
	if err := os.WriteFile(filepath.Clean(dest), rawZip, 0o600); err != nil { //nolint:gosec // explicit operator CLI output path
		return err
	}
	return printPrettyJSON(map[string]any{"ok": true, "file": dest, "bytes": len(rawZip), "shard": shard})
}

func tryRunLiveLedgerSubcommand(ctx context.Context, info *server.DaemonInfo, sub, shard, predsStr, outPath string) (bool, error) {
	printGet := func(apiPath string) (bool, error) {
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, apiPath, nil)
		if err != nil {
			return true, err
		}
		return true, printPrettyJSON(out)
	}
	printPost := func(apiPath string, body any) (bool, error) {
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, apiPath, body)
		if err != nil {
			return true, err
		}
		return true, printPrettyJSON(out)
	}
	switch sub {
	case "list":
		return printGet("/v1/lawbooks")
	case "state":
		return printGet("/v1/lawbook/" + url.PathEscape(shard) + "/state")
	case "transitions":
		return printGet("/v1/ledger/" + url.PathEscape(shard) + "/transitions")
	case "instance":
		return true, runLiveLedgerInstance(ctx, info, shard, predsStr, outPath)
	case "rotate-epoch":
		return printPost("/v1/lawbook/"+url.PathEscape(shard)+"/rotate-epoch", map[string]any{})
	case "anchor":
		return printPost("/v1/anchor", map[string]any{"shard": shard})
	case "export", "export-zip":
		return true, runLiveLedgerExportZip(ctx, info, shard, outPath)
	default:
		return false, nil
	}
}

func dispatchAutomatonViaLiveDaemon(ctx context.Context, info *server.DaemonInfo, sub, id, specFile string) error {
	switch sub {
	case "get":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/automaton/"+url.PathEscape(id), nil)
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	case "halt":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/automaton/halt", map[string]any{"id": id})
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	case "deploy", "step":
		raw, err := readCLIInputFile(specFile)
		if err != nil {
			return err
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			return err
		}
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/automaton/"+sub, body)
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	default:
		return fmt.Errorf("unknown automaton subcommand %q (expected deploy|step|halt|get)", sub)
	}
}
