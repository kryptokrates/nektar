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
	"github.com/kryptokrates/nektar-core/wallet"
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
	case "handle":
		return cmdHandle(rest)
	case "connections":
		return walletConnections(rest)
	case "connect":
		return walletConnect(rest)
	case "topup":
		return walletTopUp(rest)
	case "withdraw":
		return walletWithdraw(rest)
	case "context-key", "contextkey":
		return walletContextKey(rest)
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
	case "payee":
		return walletPayee(rest)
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
	fmt.Println(`nektar wallet — Embedded BRC-100 wallet, @nektar.run handles & BSV Desktop bridge

Basic Commands:
  nektar wallet status                                           Show available balance, @nektar.run handle & payment summary
  nektar wallet handle <show|claim <name>|resolve <name>>        Claim, inspect, or resolve a @nektar.run (bfinger) handle
  nektar wallet address [--qr] [--handle] [--identity]           Show payment address, @nektar.run handle, or identity key & terminal QR
  nektar wallet fund [--qr] [--faucet]                           Show payment QR or request free Testnet sats
  nektar wallet send --to <name@nektar.run|addr|key> --sats <n>  Send sats to a @nektar.run handle, Bitcoin address, or identity key
  nektar wallet import --packet <file> | --txid <txid>           Claim a received .payment.json file, AtomicBEEF, or mined txid
  nektar wallet connect [desktop|url] [--disconnect]             Connect BSV Desktop (json+http://127.0.0.1:3321) or external BRC-100 app
  nektar wallet topup --sats <n> [--url <url>]                   Add funds from your connected BSV Desktop / BRC-100 app
  nektar wallet withdraw --sats <n> [--url <url>]                Withdraw sats directly back to your connected BSV Desktop / BRC-100 app
  nektar wallet ledger [--format csv|json] [--since YYYY-MM-DD]  Export CSV or JSON transaction & Space anchor history

Advanced & Custody Commands:
  nektar wallet connections [--probe]                            Inspect LightBSV wirewallet endpoint, bheaderd & BRC-43 protocol metadata
  nektar wallet context-key [space]                              Derive unlinkable per-Space BRC-43 public key (bcommon/contextkey)
  nektar wallet baskets                                          List stateful BRC-100 asset baskets (anchors, vaults, escrows, carriers)
  nektar wallet utxos [--basket all|default|reserve|fuel]        List raw UTXOs by basket, keyKind (brc29|fund|custom) and maturity
  nektar wallet actions [--limit 20]                             List recent BRC-100 actions and settlement status
  nektar wallet payments [--limit 50]                            Show settled payment telemetry and low-balance alert threshold
  nektar wallet payee <key -out FILE | settle <payments.jsonl>>  Export LightBSV host payee key or settle payments.jsonl into pool
  nektar wallet sync                                             Sync SPV proofs, external deposits & stale holds
  nektar wallet sweep --to <dest> [--dry-run]                    Sweep all spendable funds with dry-run fee & chunk preview
  nektar wallet consolidate [--below 10000] [--max 100]          Merge small fragmented coins into clean reserve outputs
  nektar wallet fuel [--target 24] [--sats 2000]                 Pre-warm exact-denomination parallel fuel coins
  nektar wallet spendguard [--max-day <sats>] [--max-fee <sats>] Inspect or update SpendGuard daily & per-tx fee limits
  nektar wallet kill-switch [on|off|status]                      Inspect or toggle emergency outbound broadcast pause
  nektar wallet low-alert --sats <n>                             Set low-balance reminder threshold in satoshis (0 disables)
  nektar wallet network <main|test>                              Switch active BSV network profile (main :18420 <-> test :18430)
  nektar wallet recovery split|combine [--threshold 2 --shares 3] Shamir 2-of-3 root-seed threshold backup (offline only)`)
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

type walletLiveCall struct {
	method string
	path   string
	body   any
	strict bool
}

func runWalletOp(dataDir, netName string, live walletLiveCall, offlineFn func(*server.Toolbox, context.Context) (any, error)) error {
	if info, ok := detectDaemon(dataDir, netName); ok {
		out, err := callLiveWallet(info, live.method, live.path, live.body)
		if err == nil {
			return printJSON(out)
		}
		if live.strict {
			return err
		}
	}
	tb, opCtx, closeFn, err := openOfflineWalletToolbox(context.Background(), netName, dataDir)
	if err != nil {
		return err
	}
	defer closeFn()
	out, err := offlineFn(tb, opCtx)
	if err != nil {
		return err
	}
	return printJSON(out)
}

func walletStatus(args []string) error {
	fs := flag.NewFlagSet("wallet status", flag.ContinueOnError)
	dataDir, netName := fs.String("data-dir", "", "Data directory override"), fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodGet, path: "/v1/wallet"}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.BuildWalletSnapshot(ctx, false), nil
	})
}

func walletAddress(args []string) error {
	fs := flag.NewFlagSet("wallet address", flag.ContinueOnError)
	dataDir, netName := fs.String("data-dir", "", "Data directory override"), fs.String("network", "", "Network override")
	showQR := fs.Bool("qr", false, "Render scannable terminal QR code")
	handleQR := fs.Bool("handle", false, "Target claimed @nektar.run bfinger handle")
	identityQR := fs.Bool("identity", false, "Target BRC-100 Identity Public Key")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}

	var netOut, addr, idPub, handleAcct string
	if info, ok := detectDaemon(*dataDir, *netName); ok {
		if out, err := callLiveWallet(info, http.MethodGet, "/v1/wallet", nil); err == nil {
			if m, ok := out.(map[string]any); ok {
				netOut, _ = m["network"].(string)
				addr, _ = m["fundAddress"].(string)
				idPub, _ = m["identityPub"].(string)
				handleAcct, _ = m["handleAcct"].(string)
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
		handleAcct, _ = snap["handleAcct"].(string)
	}
	if *handleQR && handleAcct == "" {
		return fmt.Errorf("no @nektar.run handle claimed yet (claim one with: nektar wallet handle claim <name>)")
	}
	uri := "bitcoin:" + addr
	if *showQR {
		payload, heading := uri, fmt.Sprintf("BSV %s Funding Address", strings.ToUpper(netOut))
		switch {
		case *handleQR:
			payload, heading = handleAcct, fmt.Sprintf("Nektar %s Handle (@nektar.run)", strings.ToUpper(netOut))
		case *identityQR && idPub != "":
			payload, heading = idPub, fmt.Sprintf("BSV %s BRC-100 Identity Key", strings.ToUpper(netOut))
		}
		qr, err := sysutil.RenderTerminalQR(payload)
		if err != nil {
			return err
		}
		fmt.Printf("\n%s\n%sHandle   : %s\nAddress  : %s\nURI      : %s\nIdentity : %s\n", heading, qr, handleAcct, addr, uri, idPub)
		return nil
	}
	return printJSON(map[string]any{"network": netOut, "handle": handleAcct, "fundAddress": addr, "identityPub": idPub, "uri": uri})
}

func walletBaskets(args []string) error {
	fs := flag.NewFlagSet("wallet baskets", flag.ContinueOnError)
	dataDir, netName := fs.String("data-dir", "", "Data directory override"), fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodGet, path: "/v1/wallet/baskets", strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletBaskets(ctx)
	})
}

func walletUTXOs(args []string) error {
	fs := flag.NewFlagSet("wallet utxos", flag.ContinueOnError)
	basket, limit := fs.String("basket", "all", "Basket filter"), fs.Int("limit", 100, "Max UTXOs")
	dataDir, netName := fs.String("data-dir", "", "Data directory override"), fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodGet, path: fmt.Sprintf("/v1/wallet/utxos?basket=%s&limit=%d", *basket, *limit)}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletUTXOs(ctx, *basket, *limit)
	})
}

func walletActions(args []string) error {
	fs := flag.NewFlagSet("wallet actions", flag.ContinueOnError)
	limit := fs.Int("limit", 20, "Max actions to display")
	dataDir, netName := fs.String("data-dir", "", "Data directory override"), fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodGet, path: fmt.Sprintf("/v1/wallet/actions?limit=%d", *limit)}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletActions(ctx, *limit)
	})
}

func walletSync(args []string) error {
	fs := flag.NewFlagSet("wallet sync", flag.ContinueOnError)
	dataDir, netName := fs.String("data-dir", "", "Data directory override"), fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodPost, path: "/v1/wallet/sync", body: map[string]any{}, strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletSync(ctx)
	})
}

func walletPayee(args []string) error {
	ctx := context.Background()
	net := resolveEffectiveNetworkForDir("", "")
	dir := defaultDataDirForNetwork(net)
	return wallet.RunPayeeCLI(ctx, "nektar", dir, filepath.Join(dir, "wallet"), os.Stdout, os.Stderr, func(oCtx context.Context) (*wallet.Engine, func(), error) {
		rt, err := openRuntime(oCtx, "", dir, DefaultLocalPort)
		if err != nil {
			return nil, nil, err
		}
		return rt.mem.Chain().Engine(), rt.closeFn, nil
	}, args)
}
