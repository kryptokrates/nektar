package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/server"
)

func cmdFreshness(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nektar freshness <check|watch|list|unwatch> [flags]")
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	if sub == "-h" || sub == "--help" || sub == "help" {
		fmt.Println("usage: nektar freshness <check|watch|list|unwatch> [flags]")
		return nil
	}
	fs := flag.NewFlagSet("freshness "+sub, flag.ContinueOnError)
	shard := fs.String("shard", "", "Local Space/shard name (auto-resolves shardTag via daemon)")
	shardTag := fs.String("shard-tag", "", "64-hex pseudonymous shardTag")
	leafHex := fs.String("leaf", "", "64-hex fragment Leaf digest")
	batchN := fs.Int64("batch", 0, "Batch number where fragment was anchored")
	anchorTxID := fs.String("anchor-txid", "", "Optional 64-hex NektarAnchor txid for direct UTXO backstop")
	anchorVout := fs.Uint("anchor-vout", 0, "Optional NektarAnchor output index (default 0)")
	showUTXO := fs.Bool("show-utxo", false, "Resolve and display decoded fields of the latest unspent NektarAnchor UTXO output")
	label := fs.String("label", "", "Optional label for watch")
	hubs := fs.String("hubs", "", "Comma-separated Overlay Hub origins")
	offline := fs.Bool("offline", false, "Skip Overlay Hub network calls")
	force := fs.Bool("force", false, "Bypass 5-minute freshness cache")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	pos, err := parseMemoryArgs(fs, args[1:])
	if err != nil {
		return err
	}
	if sub == "check" && len(pos) > 0 && isAuditBundleFileOnDisk(pos[0]) {
		return enforceFreshnessCLI(pos[0], *netName, *offline, *hubs, *showUTXO, *asJSON)
	}
	baseURL := resolveDaemonHTTPBase(*dataDir, *netName)
	hubList := resolveFreshnessHubs(*hubs)
	switch sub {
	case "check":
		return runFreshnessCheckCLI(freshnessCheckCLIArgs{
			baseURL:    baseURL,
			hubList:    hubList,
			shard:      *shard,
			shardTag:   *shardTag,
			leafHex:    *leafHex,
			batchN:     *batchN,
			anchorTxID: *anchorTxID,
			anchorVout: uint32(min(*anchorVout, uint(^uint32(0)))),
			showUTXO:   *showUTXO,
			netName:    *netName,
			offline:    *offline,
			force:      *force,
			asJSON:     *asJSON,
		})
	case "list":
		if baseURL == "" {
			return errors.New("freshness list requires a running nektar daemon (run `nektar up`)")
		}
		raw, code, cErr := callDaemonFreshness(http.MethodGet, baseURL+"/v1/freshness/watch", nil)
		if cErr != nil || code != http.StatusOK {
			return formatFreshnessDaemonErr("list", code, cErr, raw)
		}
		fmt.Println(string(raw))
		return nil
	case "watch":
		if baseURL == "" {
			return errors.New("freshness watch requires a running nektar daemon (run `nektar up`)")
		}
		raw, code, cErr := callDaemonFreshness(http.MethodPost, baseURL+"/v1/freshness/watch", map[string]any{
			"shardTag": *shardTag, "oldBatchN": *batchN, "oldLeafHex": *leafHex, "label": *label, "hubs": hubList,
		})
		if cErr != nil || code != http.StatusOK {
			return formatFreshnessDaemonErr("watch", code, cErr, raw)
		}
		fmt.Println(string(raw))
		return nil
	case "unwatch":
		if baseURL == "" {
			return errors.New("freshness unwatch requires a running nektar daemon (run `nektar up`)")
		}
		raw, code, cErr := callDaemonFreshness(http.MethodDelete, baseURL+"/v1/freshness/watch", map[string]any{
			"shardTag": *shardTag, "oldLeafHex": *leafHex,
		})
		if cErr != nil || code != http.StatusOK {
			return formatFreshnessDaemonErr("unwatch", code, cErr, raw)
		}
		fmt.Println(string(raw))
		return nil
	default:
		return fmt.Errorf("unknown freshness subcommand %q (expected check|watch|list|unwatch)", sub)
	}
}

func formatFreshnessDaemonErr(op string, code int, err error, raw []byte) error {
	if err != nil {
		return fmt.Errorf("freshness %s failed (status=%d): %w %s", op, code, err, string(raw))
	}
	return fmt.Errorf("freshness %s failed (status=%d): %s", op, code, string(raw))
}

type freshnessCheckCLIArgs struct {
	baseURL    string
	hubList    []string
	shard      string
	shardTag   string
	leafHex    string
	batchN     int64
	anchorTxID string
	anchorVout uint32
	showUTXO   bool
	netName    string
	offline    bool
	force      bool
	asJSON     bool
}

func runFreshnessCheckCLI(a freshnessCheckCLIArgs) error {
	if strings.TrimSpace(a.shardTag) == "" && strings.TrimSpace(a.shard) == "" && strings.TrimSpace(a.anchorTxID) == "" && a.baseURL == "" {
		return errors.New("freshness check requires --shard-tag + --leaf, --anchor-txid, or a receipt.json path")
	}
	if a.baseURL != "" {
		raw, code, cErr := callDaemonFreshness(http.MethodPost, a.baseURL+"/v1/freshness/check", map[string]any{
			"shard": a.shard, "shardTag": a.shardTag, "oldBatchN": a.batchN, "oldLeafHex": a.leafHex,
			"anchorTxid": a.anchorTxID, "anchorVout": a.anchorVout, "includeLatestUtxo": a.showUTXO,
			"hubs": a.hubList, "offline": a.offline, "force": a.force,
		})
		if cErr == nil && code == http.StatusOK {
			fmt.Println(string(raw))
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	v := server.CheckFreshnessWithUTXOBackstop(ctx, server.FreshnessOverlayOptions{
		HubURLs:           a.hubList,
		ShardTag:          a.shardTag,
		OldBatchN:         a.batchN,
		OldLeafHex:        a.leafHex,
		AnchorTxID:        a.anchorTxID,
		AnchorVout:        a.anchorVout,
		Network:           a.netName,
		SpendOpts:         spendCheckOptsFromEnv(a.netName),
		IncludeLatestUTXO: a.showUTXO,
		SkipUTXOBackstop:  a.offline || strings.TrimSpace(os.Getenv("NEKTAR_OFFLINE")) == "1",
		OfflineStructural: a.offline,
	})
	if a.asJSON {
		return printJSON(v)
	}
	fmt.Printf("%s — %s\n", v.Status, v.Summary)
	printLatestUTXOBlock("  ", v.LatestUTXO)
	return nil
}

func resolveDaemonHTTPBase(dataDir, netName string) string {
	if info, ok := detectDaemon(strings.TrimSpace(dataDir), strings.TrimSpace(netName)); ok && info != nil {
		if u := strings.TrimRight(strings.TrimSpace(info.URL), "/"); u != "" {
			return u
		}
		if info.Port > 0 {
			return fmt.Sprintf("http://127.0.0.1:%d", info.Port)
		}
	}
	return ""
}

func callDaemonFreshness(method, url string, body any) ([]byte, int, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		r = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, r)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := strings.TrimSpace(os.Getenv("NEKTAR_OPERATOR_TOKEN")); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, rErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	return raw, resp.StatusCode, rErr
}
