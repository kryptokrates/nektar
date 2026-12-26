package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/server"
)

func cmdWallet(args []string) error {
	if len(args) == 0 {
		printWalletUsage()
		return nil
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "help", "-h", "--help":
		printWalletUsage()
		return nil
	case "status":
		return walletStatus(rest)
	case "address":
		return walletAddress(rest)
	case "baskets":
		return walletBaskets(rest)
	case "utxos":
		return walletUTXOs(rest)
	case "actions":
		return walletActions(rest)
	case "ledger":
		return walletLedger(rest)
	case "payments":
		return walletPayments(rest)
	case "low-alert":
		return walletLowAlert(rest)
	case "spendguard":
		return walletSpendGuard(rest)
	case "kill-switch", "kill":
		return walletKillSwitch(rest)
	case "sync":
		return walletSync(rest)
	case "fund":
		return walletFund(rest)
	case "import", "internalize":
		return walletImport(rest)
	case "send":
		return walletSend(rest)
	case "sweep":
		return walletSweep(rest)
	case "consolidate":
		return walletConsolidate(rest)
	case "fuel":
		return walletFuel(rest)
	case "recovery":
		return walletRecovery(rest)
	case "network", "switch-network":
		return cmdSwitchNetwork(rest)
	default:
		printWalletUsage()
		return fmt.Errorf("unknown wallet subcommand %q", sub)
	}
}

func printWalletUsage() {
	fmt.Println(`nektar wallet — Pure-Go BRC-100 wallet, UTXO management & network profile

Subcommands:
  nektar wallet status                                           Show confirmed/unproven/internalized/reserved balance, UTXOs by basket & fee rate
  nektar wallet address [--qr] [--identity]                      Show P2PKH funding address, BRC-100 identity pubkey & optional terminal QR
  nektar wallet baskets                                          List stateful BRC-100 asset baskets (anchors, vaults, escrows, carriers)
  nektar wallet utxos [--basket all|default|reserve|fuel]        List wallet UTXOs by basket, keyKind (brc29|fund|custom) and maturity
  nektar wallet actions [--limit 20]                             List recent BRC-100 actions and settlement status
  nektar wallet ledger [--format csv|json] [--since YYYY-MM-DD]  Export accounting/tax CSV or JSON ledger joined with Space anchors
  nektar wallet payments [--limit 50]                            Show settled payment summary and active low-balance alert threshold
  nektar wallet low-alert --sats <n>                             Set low-balance alert threshold in satoshis (0 disables)
  nektar wallet spendguard [--max-day <sats>] [--max-fee <sats>] Inspect or update SpendGuard daily & per-tx fee limits
  nektar wallet kill-switch [on|off|status]                      Inspect or toggle SpendGuard emergency broadcast kill switch
  nektar wallet sync                                             Sync external deposits, collect proofs, compact BEEFs & clean stale holds
  nektar wallet fund [--qr] [--faucet]                           Show funding address / QR or request a Testnet faucet drip
  nektar wallet import --packet <file|json> | --beef <hex|@file> [--prefix <b64> --suffix <b64> --sender <pub> --vout <n>] | --txid <txid>
                                                                 Internalize a BRC-29 payment packet / remittance, BEEF, or mined txid
  nektar wallet send --to <addr|handle|identityPub> --sats <n> [--packet-out <file.json>]
                                                                 Send sats (P2PKH or BRC-29) and optionally save a BRC-29 payment packet
  nektar wallet sweep --to <addr|handle|identityPub> [--dry-run] Sweep 100% of spendable funds (default+reserve+fuel, fund+BRC-29 keys)
  nektar wallet consolidate [--below 10000] [--max 100]          Merge fragmented small UTXOs into clean reserve outputs
  nektar wallet fuel [--target 64] [--sats 2000]                 Pre-warm exact-denomination fuel UTXOs for high-load bursts
  nektar wallet recovery split|combine [--threshold 2 --shares 3] Shamir GF(256) k-of-n root seed threshold recovery (offline only)
  nektar wallet network <main|test>                              Switch active BSV network profile (main :18420 <-> test :18430)`)
}

func openOfflineWalletToolbox(ctx context.Context, netName, dataDir string) (*server.Toolbox, context.Context, func(), error) {
	rt, err := openRuntime(ctx, netName, dataDir, DefaultLocalPort)
	if err != nil {
		return nil, nil, nil, err
	}
	tb := server.NewToolbox(rt.mem, rt.disc, nil, "operator")
	opCtx := server.WithCallerAuth(ctx, server.CallerAuth{Authenticated: true, IsOperator: true})
	return tb, opCtx, rt.closeFn, nil
}

func callLiveWallet(info *server.DaemonInfo, method, path string, body any) (any, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, strings.TrimRight(info.URL, "/")+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	tok := strings.TrimSpace(os.Getenv("NEKTAR_OPERATOR_TOKEN"))
	if tok == "" && info.DataDir != "" {
		if rawOp, rErr := os.ReadFile(filepath.Join(info.DataDir, "operator-token")); rErr == nil {
			tok = strings.TrimSpace(string(rawOp))
		}
	}
	if tok == "" {
		tok = info.AuthToken
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 65 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("daemon HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return string(raw), nil
	}
	return out, nil
}

func walletStatus(args []string) error {
	fs := flag.NewFlagSet("wallet status", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	if info, ok := detectDaemon(*dataDir, *netName); ok {
		if out, err := callLiveWallet(info, http.MethodGet, "/v1/wallet", nil); err == nil {
			return printJSON(out)
		}
	}
	tb, opCtx, closeFn, err := openOfflineWalletToolbox(context.Background(), *netName, *dataDir)
	if err != nil {
		return err
	}
	defer closeFn()
	return printJSON(tb.BuildWalletSnapshot(opCtx, false))
}

func walletAddress(args []string) error {
	fs := flag.NewFlagSet("wallet address", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	showQR := fs.Bool("qr", false, "Render scannable terminal QR code")
	identityQR := fs.Bool("identity", false, "Render BRC-100 Identity Public Key QR instead of P2PKH funding URI")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}

	var netOut, addr, idPub string
	if info, ok := detectDaemon(*dataDir, *netName); ok {
		if out, err := callLiveWallet(info, http.MethodGet, "/v1/wallet", nil); err == nil {
			if m, ok := out.(map[string]any); ok {
				netOut, _ = m["network"].(string)
				addr, _ = m["fundAddress"].(string)
				idPub, _ = m["identityPub"].(string)
			}
		}
	}
	if addr == "" {
		tb, opCtx, closeFn, err := openOfflineWalletToolbox(context.Background(), *netName, *dataDir)
		if err != nil {
			return err
		}
		defer closeFn()
		snap := tb.BuildWalletSnapshot(opCtx, false)
		netOut, _ = snap["network"].(string)
		addr, _ = snap["fundAddress"].(string)
		idPub, _ = snap["identityPub"].(string)
	}
	uri := "bitcoin:" + addr
	if *showQR {
		payload := uri
		heading := fmt.Sprintf("BSV %s Funding Address", strings.ToUpper(netOut))
		if *identityQR && idPub != "" {
			payload = idPub
			heading = fmt.Sprintf("BSV %s BRC-100 Identity Key", strings.ToUpper(netOut))
		}
		qr, err := sysutil.RenderTerminalQR(payload)
		if err != nil {
			return err
		}
		fmt.Printf("\n%s\n", heading)
		fmt.Print(qr)
		fmt.Printf("Address  : %s\n", addr)
		fmt.Printf("URI      : %s\n", uri)
		fmt.Printf("Identity : %s\n", idPub)
		return nil
	}
	return printJSON(map[string]any{
		"network":     netOut,
		"fundAddress": addr,
		"identityPub": idPub,
		"uri":         uri,
	})
}

func walletBaskets(args []string) error {
	fs := flag.NewFlagSet("wallet baskets", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	if info, ok := detectDaemon(*dataDir, *netName); ok {
		out, err := callLiveWallet(info, http.MethodGet, "/v1/wallet/baskets", nil)
		if err != nil {
			return err
		}
		return printJSON(out)
	}
	tb, opCtx, closeFn, err := openOfflineWalletToolbox(context.Background(), *netName, *dataDir)
	if err != nil {
		return err
	}
	defer closeFn()
	out, err := tb.ExecWalletBaskets(opCtx)
	if err != nil {
		return err
	}
	return printJSON(out)
}

func walletUTXOs(args []string) error {
	fs := flag.NewFlagSet("wallet utxos", flag.ContinueOnError)
	basket := fs.String("basket", "all", "Basket filter: all|default|reserve|fuel|<custom>")
	limit := fs.Int("limit", 100, "Max UTXOs to display")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	if info, ok := detectDaemon(*dataDir, *netName); ok {
		if out, err := callLiveWallet(info, http.MethodGet, fmt.Sprintf("/v1/wallet/utxos?basket=%s&limit=%d", *basket, *limit), nil); err == nil {
			return printJSON(out)
		}
	}
	tb, opCtx, closeFn, err := openOfflineWalletToolbox(context.Background(), *netName, *dataDir)
	if err != nil {
		return err
	}
	defer closeFn()
	out, err := tb.ExecWalletUTXOs(opCtx, *basket, *limit)
	if err != nil {
		return err
	}
	return printJSON(out)
}

func walletActions(args []string) error {
	fs := flag.NewFlagSet("wallet actions", flag.ContinueOnError)
	limit := fs.Int("limit", 20, "Max actions to display")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	if info, ok := detectDaemon(*dataDir, *netName); ok {
		if out, err := callLiveWallet(info, http.MethodGet, fmt.Sprintf("/v1/wallet/actions?limit=%d", *limit), nil); err == nil {
			return printJSON(out)
		}
	}
	tb, opCtx, closeFn, err := openOfflineWalletToolbox(context.Background(), *netName, *dataDir)
	if err != nil {
		return err
	}
	defer closeFn()
	out, err := tb.ExecWalletActions(opCtx, *limit)
	if err != nil {
		return err
	}
	return printJSON(out)
}

func walletSync(args []string) error {
	fs := flag.NewFlagSet("wallet sync", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	if info, ok := detectDaemon(*dataDir, *netName); ok {
		out, err := callLiveWallet(info, http.MethodPost, "/v1/wallet/sync", map[string]any{})
		if err != nil {
			return fmt.Errorf("live daemon sync failed (refusing concurrent local wallet open): %w", err)
		}
		return printJSON(out)
	}
	tb, opCtx, closeFn, err := openOfflineWalletToolbox(context.Background(), *netName, *dataDir)
	if err != nil {
		return err
	}
	defer closeFn()
	out, err := tb.ExecWalletSync(opCtx)
	if err != nil {
		return err
	}
	return printJSON(out)
}
