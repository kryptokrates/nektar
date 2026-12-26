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
		fmt.Println("Usage: nektar store <status|config> [flags]")
		return nil
	}
	sub := "status"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}
	fs := flag.NewFlagSet("store "+sub, flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON (with status)")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	ctx := context.Background()
	effNet := getNet()
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		return runLiveStoreSubcommand(ctx, info, sub, *asJSON)
	}
	return runOfflineStoreSubcommand(ctx, effNet, *dataDir, sub, *asJSON)
}

func runLiveStoreSubcommand(ctx context.Context, info *server.DaemonInfo, sub string, asJSON bool) error {
	switch sub {
	case "status":
		cfgOut, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/store/status", nil)
		if err != nil {
			cfgOut, _ = callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/store/config", nil)
		}
		stOut, _ := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/status", nil)
		sum := cli.BuildStoreCreatorSummary(true, cfgOut, stOut, collectLiveUnprovableAtoms(ctx, info))
		if asJSON {
			return printPrettyJSON(sum)
		}
		fmt.Print(formatConsoleText(cli.FormatStoreCreatorStatus(sum)))
		return nil
	case "config":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/store/config", nil)
		return firstErrOrPrint(out, err)
	default:
		return fmt.Errorf("unknown store subcommand %q (expected status|config)", sub)
	}
}

func collectLiveUnprovableAtoms(ctx context.Context, info *server.DaemonInfo) []string {
	lbOut, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/lawbooks", nil)
	if err != nil {
		return nil
	}
	var atoms []string
	for _, shard := range cli.ExtractShardList(lbOut) {
		if trOut, tErr := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/ledger/"+url.PathEscape(shard)+"/transitions", nil); tErr == nil {
			atoms = append(atoms, cli.ExtractUnprovableAtoms(shard, trOut)...)
		}
	}
	return atoms
}

func runOfflineStoreSubcommand(ctx context.Context, effNet, dataDir, sub string, asJSON bool) error {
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
		return runOfflineStoreStatus(ctx, rt, vs, asJSON)
	case "config":
		return printPrettyJSON(vs.ConfigSnapshot())
	default:
		return fmt.Errorf("unknown store subcommand %q (expected status|config)", sub)
	}
}

func runOfflineStoreStatus(ctx context.Context, rt *runtimeBundle, vs *verdictstore.Store, asJSON bool) error {
	var atoms []string
	if shards, sErr := rt.mem.DB().ListShards(); sErr == nil {
		for _, shard := range shards {
			trs, _ := rt.mem.ListAdjudicationTransitions(shard)
			for _, tr := range trs {
				if strings.EqualFold(string(tr.Verdict), "UNPROVABLE") {
					atoms = append(atoms, shard+": "+tr.QueryAtom)
				}
			}
		}
	}
	pols, tunOffers := rt.mem.ListPublishedOfferPolicies(), 0
	for _, p := range pols {
		if p.TunnelMode {
			tunOffers++
		}
	}
	wrap := map[string]any{"config": vs.ConfigSnapshot(), "settlement": vs.SettlementStats(), "tunnel": map[string]any{"offerCount": len(pols), "tunnelOfferCount": tunOffers}}
	sum := cli.BuildStoreCreatorSummary(false, wrap, server.BuildStatus(ctx, rt.mem), atoms)
	if asJSON {
		return printPrettyJSON(sum)
	}
	fmt.Print(formatConsoleText(cli.FormatStoreCreatorStatus(sum)))
	return nil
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
		dest = fmt.Sprintf("nektar-lawbook-%s.json", shard)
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
