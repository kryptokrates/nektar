package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/marketpolicy"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/server/marketsvc"
)

const marketUsageText = `Usage: nektar market [subcommand] [flags]

Subcommands:
  overview                     Show listings, Hub replica presence, Wanted bounties & money flow (default)
  policy [show|preset|export|import|check]  Manage BRC-179/BRC-181 Market Policy & portable .policy.json
  publish [<space#seq>]        Publish exact Public/Context/Vault(E2E) fragment(s) or a KeyRing epoch pass
  retract <offer-id>           Retract a listing on-chain (L1 carrier slot sweep + Hub RetirementAd)
  discover [query]             Search fragment listings and Wanted bounties across 1bsv Overlay Hubs
  buy <offer-id>               Purchase (or claim at 0 sats) & auto-adopt a verified MemoryPacket/KeyRing
  bounty <post|fulfill> ...    Post a Wanted memory bounty or fulfill an open bounty for rank payout
  reclaim <id>                 Reclaim an expired unfulfilled order or bounty after safety margin
  history                      Show "Where the money went" ledger (--csv | --json)`

func cmdMarket(args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		fmt.Println(marketUsageText)
		return nil
	}
	sub, rest := "overview", args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, rest = strings.ToLower(strings.TrimSpace(args[0])), args[1:]
	}
	if len(rest) > 0 && isHelpArg(rest[0]) {
		fmt.Println(marketUsageText)
		return nil
	}

	var positional, flagTokens []string
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if !strings.HasPrefix(tok, "-") {
			positional = append(positional, tok)
			continue
		}
		flagTokens = append(flagTokens, tok)
		if !strings.Contains(tok, "=") && !marketsvc.IsCLIBoolFlag(tok) && i+1 < len(rest) {
			i++
			flagTokens = append(flagTokens, rest[i])
		}
	}

	fs := flag.NewFlagSet("market "+sub, flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON")
	asCSV := fs.Bool("csv", false, "Export CSV (with history)")
	dryRun := fs.Bool("dry-run", false, "Preview Shared vs. Kept Private without publishing")
	keyRingMode := fs.Bool("keyring", false, "Publish a scoped epoch KeyRing pass instead of a MemoryPacket")
	space := fs.String("space", "", "Space name")
	seq := fs.Int64("seq", 0, "Fragment sequence number")
	seqsCSV := fs.String("seqs", "", "Comma-separated fragment sequence numbers")
	sats := fs.Uint64("sats", 0, "Price or bounty reward in satoshis (0 for free drop)")
	title := fs.String("title", "", "Listing title")
	domainsCSV := fs.String("domains", "", "Comma-separated domain tags (1..3)")
	hubsCSV := fs.String("hubs", "", "Comma-separated target 1bsv Overlay Hub URLs")
	epochsRange := fs.String("epochs", "", "KeyRing epoch window (e.g. 1..5)")
	intoSpace := fs.String("into-space", "", "Destination Space when buying/adopting")
	outFile := fs.String("out", "", "Output file path for 'market policy export'")
	fragmentRef := fs.String("fragment", "", "Fragment ref (<space#seq>) when fulfilling a bounty")
	direction := fs.String("direction", "", "History filter direction (all|in|out|self)")
	limit := fs.Int("limit", 50, "Maximum rows to display")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(flagTokens); err != nil {
		return err
	}

	in, err := marketsvc.BuildCLIMCPInput(marketsvc.CLIFlagArgs{
		Sub: sub, Positional: positional, Space: *space, Seq: *seq, SeqsCSV: *seqsCSV,
		Sats: *sats, Title: *title, DomainsCSV: *domainsCSV, HubsCSV: *hubsCSV,
		EpochsRange: *epochsRange, IntoSpace: *intoSpace, FragmentRef: *fragmentRef,
		Direction: *direction, Limit: *limit, DryRun: *dryRun, KeyRingMode: *keyRingMode,
	})
	if err != nil {
		return err
	}
	opts := marketPrintOpts{outFile: *outFile, asJSON: *asJSON, asCSV: *asCSV}
	ctx := context.Background()
	effNet := getNet()
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		return runLiveMarketCommand(ctx, info, in, opts)
	}
	return runOfflineMarketCommand(ctx, effNet, *dataDir, in, opts)
}

type marketPrintOpts struct {
	outFile string
	asJSON  bool
	asCSV   bool
}

func runLiveMarketCommand(ctx context.Context, info *server.DaemonInfo, in marketsvc.MCPInput, opts marketPrintOpts) error {
	var (
		out any
		err error
	)
	switch in.Action {
	case "overview":
		path := "/v1/market/overview"
		if in.Space != "" {
			path += "?space=" + url.QueryEscape(in.Space)
		}
		out, err = callLiveAPIWithContext(ctx, info, http.MethodGet, path, nil)
	case "policy":
		switch in.Op {
		case "", "show", "get":
			out, err = callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/market/policy", nil)
		case "export":
			out, err = callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/market/policy/export", nil)
		case "preset":
			out, err = callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/market/policy", map[string]any{"preset": in.Preset})
		case "import":
			out, err = callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/market/policy/import", map[string]any{"raw": in.RawPolicy})
		case "check":
			out, err = callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/market/policy/evaluate", marketpolicy.ActionRequest{
				Actor: "human", Action: firstNonEmptyStr(in.Query, "buy"), Space: in.Space,
				Domains: in.Domains, PriceSats: in.PriceSats, TeaserTitle: in.Title, OriginVerified: true,
			})
		}
	case "discover":
		q := url.Values{}
		if in.Space != "" {
			q.Set("space", in.Space)
		}
		if in.Query != "" {
			q.Set("q", in.Query)
		}
		out, err = callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/market/discover?"+q.Encode(), nil)
	case "publish":
		out, err = callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/market/publish", marketsvc.PublishInput{
			Space: in.Space, Seq: in.Seq, Seqs: in.Seqs, ProductKind: in.ProductKind,
			Title: in.Title, Domains: in.Domains, PriceSats: in.PriceSats,
			MinEpoch: in.MinEpoch, MaxEpoch: in.MaxEpoch, Hubs: in.Hubs, DryRun: in.DryRun,
		})
	case "retract":
		out, err = callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/market/retract", map[string]any{"offerId": in.OfferID})
	case "buy":
		out, err = callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/market/buy", marketsvc.BuyInput{
			OfferID: in.OfferID, TargetSpace: in.TargetSpace, MaxPriceSats: in.PriceSats,
		})
	case "bounty":
		out, err = callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/market/bounty", marketsvc.BountyInput{
			Op: in.Op, WantID: in.WantID, Query: in.Query, Domains: in.Domains,
			Sats: in.PriceSats, Space: in.Space, Seq: in.Seq,
		})
	case "reclaim":
		out, err = callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/market/reclaim", marketsvc.ReclaimInput{ID: in.ID})
	case "history":
		q := url.Values{}
		if in.Direction != "" {
			q.Set("direction", in.Direction)
		}
		if in.Space != "" {
			q.Set("space", in.Space)
		}
		if in.Limit > 0 {
			q.Set("limit", strconv.Itoa(in.Limit))
		}
		if opts.asCSV {
			q.Set("format", "csv")
		}
		out, err = callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/market/history?"+q.Encode(), nil)
	}
	if err != nil {
		return err
	}
	return printMarketResult(true, info.Network, in, out, opts)
}

func runOfflineMarketCommand(ctx context.Context, effNet, dataDir string, in marketsvc.MCPInput, opts marketPrintOpts) error {
	rt, err := openRuntime(ctx, effNet, dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	netName := resolveEffectiveNetworkForDir(effNet, dataDir)
	companionPort := "18422"
	if protocol.NormalizeNetwork(netName) == "testnet" {
		companionPort = "18432"
	}
	eng := marketsvc.New(rt.mem, rt.disc, nil, dataDir)
	eng.SetCompanionURL("http://127.0.0.1:" + companionPort)
	if in.Action == "history" && opts.asCSV {
		fmt.Print(marketsvc.ExportHistoryCSV(eng.History(marketsvc.HistoryFilter{
			Direction: in.Direction, Space: in.Space, Limit: in.Limit,
		})))
		return nil
	}
	out, err := eng.ExecMCP(ctx, in, false)
	if err != nil {
		return err
	}
	return printMarketResult(false, netName, in, out, opts)
}

func printMarketPolicyResult(in marketsvc.MCPInput, out any, opts marketPrintOpts) (bool, error) {
	rawBytes, _ := json.Marshal(out)
	var doc struct {
		Raw      string                                   `json:"raw"`
		Envelope *marketpolicy.SignedMarketPolicyEnvelope `json:"envelope"`
	}
	_ = json.Unmarshal(rawBytes, &doc)
	if in.Op == "export" {
		exportStr := doc.Raw
		if exportStr == "" && doc.Envelope != nil {
			b, _ := json.MarshalIndent(doc.Envelope, "", "  ")
			exportStr = string(b)
		}
		if strings.TrimSpace(opts.outFile) != "" {
			if err := os.WriteFile(filepath.Clean(opts.outFile), []byte(exportStr+"\n"), 0o600); err != nil { //nolint:gosec // explicit operator CLI output path
				return true, err
			}
			fmt.Printf("Saved signed Market Policy -> %s\n", filepath.Clean(opts.outFile))
			return true, nil
		}
		fmt.Println(exportStr)
		return true, nil
	}
	if !opts.asJSON && doc.Envelope != nil {
		fmt.Print(formatConsoleText(marketpolicy.FormatPolicySummary(doc.Envelope)))
		return true, nil
	}
	return false, nil
}

func printMarketResult(running bool, netName string, in marketsvc.MCPInput, out any, opts marketPrintOpts) error {
	if in.Action == "policy" {
		if handled, err := printMarketPolicyResult(in, out, opts); handled {
			return err
		}
	}
	if opts.asCSV {
		if m, ok := out.(map[string]any); ok {
			if raw, ok := m["raw"].(string); ok {
				fmt.Print(raw)
				return nil
			}
		}
	}
	if opts.asJSON {
		return printPrettyJSON(out)
	}
	switch in.Action {
	case "overview":
		fmt.Print(formatConsoleText(cli.FormatMarketOverview(running, netName, out)))
		return nil
	case "publish":
		fmt.Print(formatConsoleText(cli.FormatMarketPublishResult(out, in.DryRun)))
		return nil
	case "history":
		fmt.Print(formatConsoleText(cli.FormatMarketHistory(out)))
		return nil
	default:
		return printPrettyJSON(out)
	}
}
