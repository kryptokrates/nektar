package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/server/marketsvc"
)

const marketUsageText = `Usage: nektar market [subcommand] [flags]

Subcommands:
  overview                     Show listings, Hub replica presence, Wanted bounties & money flow (default)
  publish [<space#seq>]        Publish exact Public/Context fragment(s) or a scoped KeyRing epoch pass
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
	sub := "overview"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}
	if len(rest) > 0 && isHelpArg(rest[0]) {
		fmt.Println(marketUsageText)
		return nil
	}

	var positional []string
	var flagTokens []string
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if !strings.HasPrefix(tok, "-") {
			positional = append(positional, tok)
			continue
		}
		flagTokens = append(flagTokens, tok)
		if !strings.Contains(tok, "=") && !isMarketBoolFlag(tok) && i+1 < len(rest) {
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
	fragmentRef := fs.String("fragment", "", "Fragment ref (<space#seq>) when fulfilling a bounty")
	direction := fs.String("direction", "", "History filter direction (all|in|out|self)")
	limit := fs.Int("limit", 50, "Maximum rows to display")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(flagTokens); err != nil {
		return err
	}

	in, err := buildMarketMCPInput(sub, positional, *space, *seq, *seqsCSV, *sats, *title, *domainsCSV, *hubsCSV, *epochsRange, *intoSpace, *fragmentRef, *direction, *limit, *dryRun, *keyRingMode)
	if err != nil {
		return err
	}
	ctx := context.Background()
	effNet := getNet()
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		return runLiveMarketCommand(ctx, info, in, *asJSON, *asCSV)
	}
	return runOfflineMarketCommand(ctx, effNet, *dataDir, in, *asJSON, *asCSV)
}

func isMarketBoolFlag(tok string) bool {
	name := strings.TrimLeft(tok, "-")
	switch name {
	case "json", "csv", "dry-run", "keyring", "mainnet", "testnet", "h", "help":
		return true
	default:
		return false
	}
}

func parseSpaceSeqArg(raw string) (string, int64) {
	sp, seqStr, ok := strings.Cut(strings.TrimSpace(raw), "#")
	if !ok {
		return strings.TrimSpace(raw), 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(seqStr), 10, 64)
	return strings.TrimSpace(sp), n
}

func buildMarketMCPInput(
	sub string,
	pos []string,
	space string,
	seq int64,
	seqsCSV string,
	sats uint64,
	title, domainsCSV, hubsCSV, epochsRange, intoSpace, fragmentRef, direction string,
	limit int,
	dryRun, keyRingMode bool,
) (marketsvc.MCPInput, error) {
	in := marketsvc.MCPInput{
		Action:      sub,
		Space:       strings.TrimSpace(space),
		Seq:         seq,
		Title:       strings.TrimSpace(title),
		Domains:     parseStrCSV(domainsCSV),
		Hubs:        parseStrCSV(hubsCSV),
		PriceSats:   sats,
		TargetSpace: strings.TrimSpace(intoSpace),
		Direction:   strings.TrimSpace(direction),
		Limit:       limit,
		DryRun:      dryRun,
	}
	for _, tok := range parseStrCSV(seqsCSV) {
		if n, err := strconv.ParseInt(tok, 10, 64); err == nil && n > 0 {
			in.Seqs = append(in.Seqs, n)
		}
	}
	if keyRingMode {
		in.ProductKind = "keyring_pass"
	}
	if a, b, ok := strings.Cut(strings.TrimSpace(epochsRange), ".."); ok {
		in.MinEpoch, _ = strconv.ParseUint(strings.TrimSpace(a), 10, 64)
		in.MaxEpoch, _ = strconv.ParseUint(strings.TrimSpace(b), 10, 64)
		in.ProductKind = "keyring_pass"
	}

	switch sub {
	case "overview", "list", "status":
		in.Action = "overview"
	case "publish":
		if len(pos) > 0 {
			pSpace, pSeq := parseSpaceSeqArg(pos[0])
			if in.Space == "" && pSpace != "" {
				in.Space = pSpace
			}
			if in.Seq == 0 && pSeq > 0 {
				in.Seq = pSeq
			}
		}
	case "retract":
		if len(pos) == 0 {
			return in, errors.New("usage: nektar market retract <offer-id>")
		}
		in.OfferID = strings.TrimSpace(pos[0])
	case "discover":
		if len(pos) > 0 {
			in.Query = strings.TrimSpace(strings.Join(pos, " "))
		}
	case "buy":
		if len(pos) == 0 {
			return in, errors.New("usage: nektar market buy <offer-id> [--into-space <space>]")
		}
		in.OfferID = strings.TrimSpace(pos[0])
	case "bounty":
		if len(pos) == 0 {
			return in, errors.New("usage: nektar market bounty <post|fulfill> ...")
		}
		in.Op = strings.ToLower(strings.TrimSpace(pos[0]))
		if in.Op == "post" && len(pos) > 1 {
			in.Query = strings.TrimSpace(strings.Join(pos[1:], " "))
		} else if in.Op == "fulfill" && len(pos) > 1 {
			in.WantID = strings.TrimSpace(pos[1])
		}
		if fragmentRef != "" {
			fSpace, fSeq := parseSpaceSeqArg(fragmentRef)
			if fSpace != "" {
				in.Space = fSpace
			}
			if fSeq > 0 {
				in.Seq = fSeq
			}
		}
	case "reclaim":
		if len(pos) == 0 {
			return in, errors.New("usage: nektar market reclaim <id>")
		}
		in.ID = strings.TrimSpace(pos[0])
	case "history":
		// flags populate filter
	default:
		return in, fmt.Errorf("unknown market subcommand %q (run 'nektar market --help')", sub)
	}
	return in, nil
}

func runLiveMarketCommand(ctx context.Context, info *server.DaemonInfo, in marketsvc.MCPInput, asJSON, asCSV bool) error {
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
		if asCSV {
			q.Set("format", "csv")
		}
		out, err = callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/market/history?"+q.Encode(), nil)
	}
	if err != nil {
		return err
	}
	return printMarketResult(true, info.Network, in, out, asJSON, asCSV)
}

func runOfflineMarketCommand(ctx context.Context, effNet, dataDir string, in marketsvc.MCPInput, asJSON, asCSV bool) error {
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
	eng := marketsvc.New(rt.mem, rt.disc, nil, "http://127.0.0.1:"+companionPort)
	if in.Action == "history" && asCSV {
		csvText := marketsvc.ExportHistoryCSV(eng.History(marketsvc.HistoryFilter{
			Direction: in.Direction, Space: in.Space, Limit: in.Limit,
		}))
		fmt.Print(csvText)
		return nil
	}
	out, err := eng.ExecMCP(ctx, in, false)
	if err != nil {
		return err
	}
	return printMarketResult(false, netName, in, out, asJSON, asCSV)
}

func printMarketResult(running bool, netName string, in marketsvc.MCPInput, out any, asJSON, asCSV bool) error {
	if asCSV {
		if m, ok := out.(map[string]any); ok {
			if raw, ok := m["raw"].(string); ok {
				fmt.Print(raw)
				return nil
			}
		}
	}
	if asJSON {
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
