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

	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verdictstore"
)

func cmdStore(args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		fmt.Println("Usage: nektar store <status|config|list|submit|endorse|evaluate> [flags]")
		return nil
	}
	sub := "status"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}
	fs := flag.NewFlagSet("store "+sub, flag.ContinueOnError)
	id := fs.String("id", "", "Community pool submission ID")
	title := fs.String("title", "", "Community Markdown note title")
	authorPub := fs.String("author-pub", "", "Author compressed pubkey hex")
	mdFile := fs.String("file", "", "Path to Markdown file for submission")
	payerPub := fs.String("payer-pub", "", "Endorsing payer compressed pubkey hex")
	payerSig := fs.String("payer-sig", "", "Endorsing payer signature hex")
	paymentBeef := fs.String("payment-beef", "", "Settled SPV AtomicBEEF endorsement payment hex")
	agentID := fs.String("agent", "local-agent", "Agent ID for evaluate")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON (with status)")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	ctx := context.Background()
	effNet := getNet()
	f := storeCLIFlags{
		id: *id, title: *title, authorPub: *authorPub, mdFile: *mdFile,
		payerPub: *payerPub, payerSig: *payerSig, paymentBeef: *paymentBeef, agentID: *agentID, asJSON: *asJSON,
	}
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		return runLiveStoreSubcommand(ctx, info, sub, f)
	}
	return runOfflineStoreSubcommand(ctx, effNet, *dataDir, sub, f)
}

type storeCLIFlags struct {
	id, title, authorPub, mdFile    string
	payerPub, payerSig, paymentBeef string
	agentID                         string
	asJSON                          bool
}

func runLiveStoreSubcommand(ctx context.Context, info *server.DaemonInfo, sub string, f storeCLIFlags) error {
	switch sub {
	case "status":
		cfgOut, _ := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/store/config", nil)
		stOut, _ := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/status", nil)
		poolOut, _ := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/pool/submissions", nil)
		sum := cli.BuildStoreCreatorSummary(true, cfgOut, stOut, poolOut, collectLiveUnprovableAtoms(ctx, info))
		if f.asJSON {
			return printPrettyJSON(sum)
		}
		fmt.Print(formatConsoleText(cli.FormatStoreCreatorStatus(sum)))
		return nil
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
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/pool/evaluate", map[string]string{"agentId": f.agentID, "submissionId": f.id})
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	default:
		return fmt.Errorf("unknown store subcommand %q (expected status|config|list|submit|endorse|evaluate)", sub)
	}
}

func collectLiveUnprovableAtoms(ctx context.Context, info *server.DaemonInfo) []string {
	lbOut, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/lawbooks", nil)
	if err != nil {
		return nil
	}
	lbMap, _ := lbOut.(map[string]any)
	rawShards, _ := lbMap["shards"].([]any)
	var atoms []string
	for _, s := range rawShards {
		shard := strings.TrimSpace(fmt.Sprint(s))
		if shard == "" {
			continue
		}
		trOut, tErr := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/ledger/"+url.PathEscape(shard)+"/transitions", nil)
		if tErr != nil {
			continue
		}
		trMap, _ := trOut.(map[string]any)
		trs, _ := trMap["transitions"].([]any)
		for _, item := range trs {
			row, _ := item.(map[string]any)
			if strings.EqualFold(fmt.Sprint(row["verdict"]), "UNPROVABLE") {
				atoms = append(atoms, shard+": "+fmt.Sprint(row["queryAtom"]))
			}
		}
	}
	return atoms
}

func runOfflineStoreSubcommand(ctx context.Context, effNet, dataDir, sub string, f storeCLIFlags) error {
	rt, err := openRuntime(ctx, effNet, dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	vs, err := verdictstore.New(rt.mem, verdictstore.Config{CheckoutHMACSecret: strings.TrimSpace(os.Getenv("NEKTAR_CHECKOUT_HMAC_SECRET"))})
	if err != nil {
		return err
	}
	switch sub {
	case "status":
		var atoms []string
		if shards, sErr := rt.mem.DB().ListShards(); sErr == nil {
			for _, shard := range shards {
				if trs, tErr := rt.mem.ListAdjudicationTransitions(shard); tErr == nil {
					for _, tr := range trs {
						if strings.EqualFold(tr.Verdict, "UNPROVABLE") {
							atoms = append(atoms, shard+": "+tr.QueryAtom)
						}
					}
				}
			}
		}
		sum := cli.BuildStoreCreatorSummary(false, vs.ConfigSnapshot(), server.BuildStatus(ctx, rt.mem), vs.ListCommunityNotes(), atoms)
		if f.asJSON {
			return printPrettyJSON(sum)
		}
		fmt.Print(formatConsoleText(cli.FormatStoreCreatorStatus(sum)))
		return nil
	case "config":
		return printPrettyJSON(vs.ConfigSnapshot())
	case "list", "pool-list":
		return printPrettyJSON(vs.ListCommunityNotes())
	case "submit", "pool-submit":
		rawMD, rErr := readCLIInputFile(f.mdFile)
		if rErr != nil {
			return rErr
		}
		res, sErr := vs.SubmitCommunityNote(ctx, verdictstore.SubmitPoolNoteInput{ID: f.id, Title: f.title, AuthorPubHex: f.authorPub, Markdown: string(rawMD)})
		if sErr != nil {
			return sErr
		}
		return printPrettyJSON(res)
	case "endorse", "pool-endorse":
		res, eErr := vs.EndorseCommunityNoteWithBSV(ctx, verdictstore.EndorsePoolNoteInput{SubmissionID: f.id, PayerPubHex: f.payerPub, PayerSigHex: f.payerSig, PaymentBeefHex: f.paymentBeef})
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
		return fmt.Errorf("unknown store subcommand %q (expected status|config|list|submit|endorse|evaluate)", sub)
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(info.URL, "/")+"/v1/lawbook/"+url.PathEscape(shard)+"/export", nil) //nolint:gosec // verified loopback daemon URL
	if err != nil {
		return err
	}
	if tok := resolveLiveOperatorToken(info); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req) //nolint:gosec // verified loopback daemon URL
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
	switch sub {
	case "list":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/lawbooks", nil)
		return true, firstErrOrPrint(out, err)
	case "state":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/lawbook/"+url.PathEscape(shard)+"/state", nil)
		return true, firstErrOrPrint(out, err)
	case "transitions":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/ledger/"+url.PathEscape(shard)+"/transitions", nil)
		return true, firstErrOrPrint(out, err)
	case "instance":
		return true, runLiveLedgerInstance(ctx, info, shard, predsStr, outPath)
	case "rotate-epoch":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/lawbook/"+url.PathEscape(shard)+"/rotate-epoch", map[string]any{})
		return true, firstErrOrPrint(out, err)
	case "anchor":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/anchor", map[string]any{"shard": shard})
		return true, firstErrOrPrint(out, err)
	case "export", "export-zip":
		return true, runLiveLedgerExportZip(ctx, info, shard, outPath)
	default:
		return false, nil
	}
}

func firstErrOrPrint(out any, err error) error {
	if err != nil {
		return err
	}
	return printPrettyJSON(out)
}
