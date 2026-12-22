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
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: nektar store <catalog|publish|order|fund|complete> [flags]")
		return nil
	}
	sub := args[0]
	fs := flag.NewFlagSet("store "+sub, flag.ContinueOnError)
	ledger := bindLedgerFlag(fs, "Law Book ledger to publish")
	title := fs.String("title", "", "Listing title")
	price := fs.Uint64("price", 1000, "Price in satoshis")
	listingID := fs.String("listing", "", "Listing ID")
	buyerPub := fs.String("buyer-pub", "", "Buyer compressed pubkey hex")
	orderID := fs.String("order", "", "Order ID")
	escrowBeef := fs.String("escrow-beef", "", "Hex AtomicBEEF of funded DisclosureSale escrow tx")
	escrowVout := fs.Uint("escrow-vout", 0, "Output index of DisclosureSale escrow UTXO")
	settlementRef := fs.String("txid", "", "64-hex BSV settlement txid (for locally funded escrow)")
	checkoutTok := fs.String("checkout-token", "", "Verified enterprise checkout token")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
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
	case "catalog":
		items, err := vs.ListCatalog()
		if err != nil {
			return err
		}
		return printPrettyJSON(items)
	case "publish":
		l, err := vs.PublishLawBook(ctx, verdictstore.PublishLawBookInput{
			Shard: *ledger, Title: *title, PriceSats: *price,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(l)
	case "order":
		o, err := vs.CreateOrder(ctx, verdictstore.CreateOrderInput{
			ListingID: *listingID, BuyerPubHex: *buyerPub,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(o)
	case "fund":
		o, err := vs.FundOrderEscrow(ctx, *orderID)
		if err != nil {
			return err
		}
		return printPrettyJSON(o)
	case "complete":
		u, err := vs.CompleteOrderAndUnlock(ctx, verdictstore.CompleteOrderInput{
			OrderID:       *orderID,
			EscrowBeefHex: *escrowBeef,
			EscrowVout:    uint32(*escrowVout), // #nosec G115
			SettlementRef: *settlementRef,
			CheckoutToken: *checkoutTok,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(map[string]any{"order": u.Order, "buyTxId": u.BuyTxID, "verified": u.Verified, "zipBytes": len(u.ZipBytes)})
	default:
		return fmt.Errorf("unknown store subcommand %q (expected catalog|publish|order|fund|complete)", sub)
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
	if tok := firstNonEmptyStr(info.AuthToken, info.Token); tok != "" {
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
