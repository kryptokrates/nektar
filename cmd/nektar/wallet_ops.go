package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/kryptokrates/nektar-core/protocol"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/server"
)

func walletFund(args []string) error {
	fs := flag.NewFlagSet("wallet fund", flag.ContinueOnError)
	faucet := fs.Bool("faucet", false, "Request a Testnet faucet drip")
	showQR := fs.Bool("qr", false, "Render scannable terminal QR code")
	hubURL := fs.String("hub", "", "Optional Hub URL for faucet drip")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	if *faucet {
		body := map[string]any{"action": "fund", "faucet": true, "sync": true, "hubUrl": strings.TrimSpace(*hubURL)}
		if info, ok := detectDaemon(*dataDir, *netName); ok {
			out, err := callLiveWallet(info, http.MethodPost, "/v1/tools/node", body)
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
		out, err := tb.ExecFund(opCtx, server.FundToolInput{Faucet: true, Sync: true, HubURL: strings.TrimSpace(*hubURL)})
		if err != nil {
			return err
		}
		return printJSON(out)
	}
	var addrArgs []string
	if *dataDir != "" {
		addrArgs = append(addrArgs, "-data-dir", *dataDir)
	}
	if *netName != "" {
		addrArgs = append(addrArgs, "-network", *netName)
	}
	if *showQR {
		addrArgs = append(addrArgs, "-qr")
	}
	return walletAddress(addrArgs)
}

func parseBRC29PacketArg(raw string) (*server.BRC29PaymentPacket, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	var data []byte
	switch {
	case strings.HasPrefix(s, "@"):
		b, err := os.ReadFile(strings.TrimPrefix(s, "@"))
		if err != nil {
			return nil, err
		}
		data = b
	case strings.HasPrefix(s, "{"):
		data = []byte(s)
	default:
		b, err := os.ReadFile(s)
		if err != nil {
			return nil, fmt.Errorf("read payment packet %q: %w", s, err)
		}
		data = b
	}
	var pkt server.BRC29PaymentPacket
	if err := json.Unmarshal(data, &pkt); err != nil {
		return nil, fmt.Errorf("decode BRC-29 payment packet JSON: %w", err)
	}
	return &pkt, nil
}

func walletImport(args []string) error {
	fs := flag.NewFlagSet("wallet import", flag.ContinueOnError)
	packetFlag := fs.String("packet", "", "nektar-brc29-payment/v1 JSON file path, @file, or inline JSON")
	beefFlag := fs.String("beef", "", "BEEF/AtomicBEEF hex string, or @path/to/file")
	txidFlag := fs.String("txid", "", "Mined BSV transaction ID to fetch and verify")
	voutFlag := fs.Uint("vout", 0, "BRC-29 output index (default 0)")
	prefixFlag := fs.String("prefix", "", "BRC-29 base64 derivation prefix")
	suffixFlag := fs.String("suffix", "", "BRC-29 base64 derivation suffix")
	senderFlag := fs.String("sender", "", "BRC-29 66-hex sender identity pubkey")
	descFlag := fs.String("desc", "", "Optional payment description")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}

	pkt, err := parseBRC29PacketArg(*packetFlag)
	if err != nil {
		return err
	}
	beefHex := strings.TrimSpace(*beefFlag)
	if after, ok := strings.CutPrefix(beefHex, "@"); ok {
		raw, rErr := os.ReadFile(after)
		if rErr != nil {
			return rErr
		}
		trimmed := strings.TrimSpace(string(raw))
		if _, hErr := hex.DecodeString(trimmed); hErr == nil && len(trimmed)%2 == 0 {
			beefHex = trimmed
		} else {
			beefHex = hex.EncodeToString(raw)
		}
	}
	in := server.WalletImportInput{
		TxID:              strings.TrimSpace(*txidFlag),
		BEEFHex:           beefHex,
		OutputIndex:       uint32(*voutFlag),
		DerivationPrefix:  strings.TrimSpace(*prefixFlag),
		DerivationSuffix:  strings.TrimSpace(*suffixFlag),
		SenderIdentityKey: strings.TrimSpace(*senderFlag),
		Description:       strings.TrimSpace(*descFlag),
		Packet:            pkt,
	}
	if in.Packet == nil && in.BEEFHex == "" && in.TxID == "" {
		return errors.New("usage: nektar wallet import --packet <file|json> | --beef <hex|@file> [--prefix <b64> --suffix <b64> --sender <pub>] | --txid <txid>")
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodPost, path: "/v1/wallet/import", body: in, strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletImport(ctx, in)
	})
}

func maybeWritePaymentPacketFile(out any, packetOutPath string) error {
	p := strings.TrimSpace(packetOutPath)
	if p == "" {
		return nil
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	var env struct {
		PaymentPacket *server.BRC29PaymentPacket `json:"paymentPacket"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.PaymentPacket == nil {
		return errors.New("--packet-out requires a BRC-29 identity/handle destination (P2PKH sends have no BRC-29 remittance packet)")
	}
	formatted, err := json.MarshalIndent(env.PaymentPacket, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, append(formatted, '\n'), 0o600)
}

func walletSend(args []string) error {
	fs := flag.NewFlagSet("wallet send", flag.ContinueOnError)
	to := fs.String("to", "", "Destination P2PKH address, <handle>@domain, or 66-hex BRC-100 identity pubkey")
	sats := fs.Uint64("sats", 0, "Amount in satoshis to send")
	desc := fs.String("desc", "nektar wallet send", "Action description")
	packetOut := fs.String("packet-out", "", "Optional path to save nektar-brc29-payment/v1 JSON remittance packet")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	if strings.TrimSpace(*to) == "" || *sats == 0 {
		return errors.New("usage: nektar wallet send --to <address|handle@domain|identityPub> --sats <n> [--packet-out <file.json>]")
	}
	req := server.WalletSendInput{To: strings.TrimSpace(*to), Sats: *sats, Description: *desc}
	if info, ok := detectDaemon(*dataDir, *netName); ok {
		out, err := callLiveWallet(info, http.MethodPost, "/v1/wallet/send", req)
		if err != nil {
			return err
		}
		if err := maybeWritePaymentPacketFile(out, *packetOut); err != nil {
			return err
		}
		return printJSON(out)
	}
	tb, opCtx, closeFn, err := openOfflineWalletToolbox(context.Background(), *netName, *dataDir)
	if err != nil {
		return err
	}
	defer closeFn()
	out, err := tb.ExecWalletSend(opCtx, req)
	if err != nil {
		return err
	}
	if err := maybeWritePaymentPacketFile(out, *packetOut); err != nil {
		return err
	}
	return printJSON(out)
}

func walletSweep(args []string) error {
	fs := flag.NewFlagSet("wallet sweep", flag.ContinueOnError)
	to := fs.String("to", "", "Destination P2PKH address, <handle>@domain, or 66-hex BRC-100 pubkey")
	dryRun := fs.Bool("dry-run", false, "Preview exact chunk count, miner fees, net payout, and locked covenants without broadcasting")
	includeCarriers := fs.Bool("include-carriers", false, "Also sweep net-positive (>20 sat) carrier funding slots")
	revokeCarriers := fs.Bool("revoke-carriers", false, "Emergency kill-switch: also spend 1-sat PushDrop carrier funding slots")
	maxPerTx := fs.Int("max-per-tx", nwallet.DefaultSweepChunkInputs, "Maximum inputs per sweep transaction chunk")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	if strings.TrimSpace(*to) == "" {
		return errors.New("usage: nektar wallet sweep --to <address|handle@domain|pubkey> [--dry-run] [--revoke-carriers]")
	}
	req := server.WalletSweepInput{
		To: strings.TrimSpace(*to), DryRun: *dryRun, IncludeCarriers: *includeCarriers,
		RevokeCarriers: *revokeCarriers, MaxPerTx: *maxPerTx,
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodPost, path: "/v1/wallet/sweep", body: req, strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletSweep(ctx, req)
	})
}

func walletConsolidate(args []string) error {
	fs := flag.NewFlagSet("wallet consolidate", flag.ContinueOnError)
	below, maxIn := fs.Uint64("below", 10_000, "Merge UTXOs below sats"), fs.Int("max", 100, "Max inputs")
	dataDir, netName := fs.String("data-dir", "", "Data dir"), fs.String("network", "", "Network")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	req := nwallet.ConsolidateArgs{BelowSats: *below, MaxInputs: *maxIn}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodPost, path: "/v1/wallet/consolidate", body: req, strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletConsolidate(ctx, req)
	})
}

func walletFuel(args []string) error {
	fs := flag.NewFlagSet("wallet fuel", flag.ContinueOnError)
	target, sats := fs.Int("target", 24, "Target fuel UTXOs"), fs.Uint64("sats", 2000, "Sats per fuel UTXO")
	warmPostage := fs.Bool("warm-postage", true, "Pre-mint carrier postage trees")
	dataDir, netName := fs.String("data-dir", "", "Data dir"), fs.String("network", "", "Network")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	body := map[string]any{"target": *target, "sats": *sats, "warmPostage": *warmPostage}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodPost, path: "/v1/wallet/fuel", body: body, strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletFuel(ctx, *target, *sats)
	})
}

func walletPayments(args []string) error {
	fs := flag.NewFlagSet("wallet payments", flag.ContinueOnError)
	limit := fs.Int("limit", 50, "Max payment records")
	dataDir, netName := fs.String("data-dir", "", "Data dir"), fs.String("network", "", "Network")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodGet, path: fmt.Sprintf("/v1/wallet/payments?limit=%d", *limit), strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletPayments(ctx, *limit)
	})
}

func walletLowAlert(args []string) error {
	fs := flag.NewFlagSet("wallet low-alert", flag.ContinueOnError)
	sats := fs.Uint64("sats", 0, "Low-balance alert threshold in satoshis (0 disables)")
	dataDir, netName := fs.String("data-dir", "", "Data dir"), fs.String("network", "", "Network")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodPost, path: "/v1/wallet/low-alert", body: map[string]any{"sats": *sats}, strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletSetLowAlert(ctx, *sats)
	})
}

func walletSpendGuard(args []string) error {
	fs := flag.NewFlagSet("wallet spendguard", flag.ContinueOnError)
	maxDay, maxFee := fs.Uint64("max-day", 0, "Max daily spend sats"), fs.Uint64("max-fee", 0, "Max per-tx fee sats")
	dataDir, netName := fs.String("data-dir", "", "Data dir"), fs.String("network", "", "Network")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	if *maxDay == 0 && *maxFee == 0 {
		return walletStatus(args)
	}
	req := server.UpdateSpendGuardInput{MaxPerDaySats: *maxDay, MaxFeePerTxSats: *maxFee}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodPost, path: "/v1/wallet/spendguard", body: req, strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecUpdateSpendGuard(ctx, req)
	})
}

func walletKillSwitch(args []string) error {
	fs := flag.NewFlagSet("wallet kill-switch", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return err
	}
	mode := "status"
	if len(pos) > 0 {
		mode = strings.ToLower(strings.TrimSpace(pos[0]))
	}
	if mode == "status" {
		if info, ok := detectDaemon(*dataDir, *netName); ok {
			out, lErr := callLiveWallet(info, http.MethodGet, "/v1/wallet", nil)
			if lErr != nil {
				return lErr
			}
			if m, ok := out.(map[string]any); ok {
				return printJSON(map[string]any{"ok": true, "killSwitch": m["killSwitch"]})
			}
			return printJSON(out)
		}
		tb, opCtx, closeFn, oErr := openOfflineWalletToolbox(context.Background(), *netName, *dataDir)
		if oErr != nil {
			return oErr
		}
		defer closeFn()
		snap := tb.BuildWalletSnapshot(opCtx, false)
		return printJSON(map[string]any{"ok": true, "killSwitch": snap["killSwitch"]})
	}
	var enabled bool
	switch mode {
	case "on", "enable", "true", "1":
		enabled = true
	case "off", "disable", "false", "0":
		enabled = false
	default:
		return fmt.Errorf("usage: nektar wallet kill-switch [on|off|status] (got %q)", mode)
	}
	if info, ok := detectDaemon(*dataDir, *netName); ok {
		out, lErr := callLiveWallet(info, http.MethodPost, "/v1/automation/kill", map[string]any{"enabled": enabled})
		if lErr != nil {
			return lErr
		}
		return printJSON(out)
	}
	tb, opCtx, closeFn, err := openOfflineWalletToolbox(context.Background(), *netName, *dataDir)
	if err != nil {
		return err
	}
	defer closeFn()
	out, err := tb.ExecDecideApproval(opCtx, server.DecideApprovalInput{SetKillSwitch: &enabled})
	if err != nil {
		return err
	}
	return printJSON(out)
}

func walletRecovery(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nektar wallet recovery <split|combine> [flags]")
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]
	switch sub {
	case "split":
		fs := flag.NewFlagSet("wallet recovery split", flag.ContinueOnError)
		threshold := fs.Int("threshold", 2, "Minimum shares required to reconstruct (k)")
		sharesN := fs.Int("shares", 3, "Total shares to generate (n)")
		dataDir := fs.String("data-dir", "", "Data directory override")
		getNet := registerNetworkFlags(fs, "")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		effNet := protocol.ResolveEffectiveNetwork(getNet(), "")
		dir := strings.TrimSpace(*dataDir)
		if dir == "" {
			dir = defaultDataDirForNetwork(effNet)
		}
		pubHex, shares, err := nwallet.SplitIdentityFile(filepath.Join(dir, "wallet"), effNet, *threshold, *sharesN)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{
			"ok":          true,
			"network":     effNet,
			"identityPub": pubHex,
			"threshold":   *threshold,
			"total":       *sharesN,
			"shares":      shares,
		})
	case "combine":
		fs := flag.NewFlagSet("wallet recovery combine", flag.ContinueOnError)
		overwrite := fs.Bool("overwrite", false, "Overwrite an existing different identity.json")
		dataDir := fs.String("data-dir", "", "Target data directory override")
		getNet := registerNetworkFlags(fs, "")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 2 {
			return errors.New("usage: nektar wallet recovery combine [--network testnet|main] [--data-dir <dir>] <share1> <share2> [...]")
		}
		effNet := protocol.ResolveEffectiveNetwork(getNet(), "")
		dir := strings.TrimSpace(*dataDir)
		if dir == "" {
			dir = defaultDataDirForNetwork(effNet)
		}
		if err := protocol.VerifyOrInitDataDirSentinel(dir, effNet); err != nil {
			return err
		}
		pubHex, err := nwallet.RestoreIdentityFromShares(filepath.Join(dir, "wallet"), effNet, fs.Args(), *overwrite)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{
			"ok":          true,
			"network":     effNet,
			"dataDir":     dir,
			"identityPub": pubHex,
		})
	default:
		return fmt.Errorf("unknown wallet recovery subcommand %q (use split|combine)", sub)
	}
}

func walletConnections(args []string) error {
	fs := flag.NewFlagSet("wallet connections", flag.ContinueOnError)
	probe := fs.Bool("probe", true, "Probe local BSV Desktop (:3321) and bheaderd (:8090)")
	dataDir, netName := fs.String("data-dir", "", "Data dir"), fs.String("network", "", "Network")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	q := ""
	if *probe {
		q = "?probe=1"
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodGet, path: "/v1/wallet/connections" + q, strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletConnections(ctx, *probe)
	})
}

func walletConnect(args []string) error {
	fs := flag.NewFlagSet("wallet connect", flag.ContinueOnError)
	urlFlag := fs.String("url", "", "BRC-100 wallet URL")
	disconnect := fs.Bool("disconnect", false, "Clear linked external BRC-100 wallet")
	dataDir, netName := fs.String("data-dir", "", "Data dir"), fs.String("network", "", "Network")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return err
	}
	target := strings.TrimSpace(*urlFlag)
	if target == "" && len(pos) > 0 {
		target = strings.TrimSpace(pos[0])
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodPost, path: "/v1/wallet/connections", body: server.WalletBridgeInput{URL: target, Disconnect: *disconnect}, strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletConnect(ctx, target, *disconnect)
	})
}

func walletTopUp(args []string) error    { return walletBridgeMove("topup", "/v1/wallet/topup", args) }
func walletWithdraw(args []string) error { return walletBridgeMove("withdraw", "/v1/wallet/withdraw", args) }

func walletBridgeMove(verb, route string, args []string) error {
	fs := flag.NewFlagSet("wallet "+verb, flag.ContinueOnError)
	sats := fs.Uint64("sats", 0, "Amount in satoshis")
	urlFlag, desc := fs.String("url", "", "BRC-100 URL override"), fs.String("desc", "", "Description")
	dataDir, netName := fs.String("data-dir", "", "Data dir"), fs.String("network", "", "Network")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return err
	}
	if *sats == 0 {
		return fmt.Errorf("usage: nektar wallet %s --sats <n> [--url <url>]", verb)
	}
	req := server.WalletBridgeInput{URL: strings.TrimSpace(*urlFlag), Sats: *sats, Description: strings.TrimSpace(*desc)}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodPost, path: route, body: req, strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		if verb == "topup" {
			return tb.ExecWalletTopUp(ctx, req.URL, req.Sats, req.Description)
		}
		return tb.ExecWalletWithdraw(ctx, req.URL, req.Sats, req.Description)
	})
}

func walletContextKey(args []string) error {
	fs := flag.NewFlagSet("wallet context-key", flag.ContinueOnError)
	space := fs.String("space", "", "Space name (default: personal)")
	dataDir, netName := fs.String("data-dir", "", "Data dir"), fs.String("network", "", "Network")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return err
	}
	sp := strings.TrimSpace(*space)
	if sp == "" && len(pos) > 0 {
		sp = strings.TrimSpace(pos[0])
	}
	if sp == "" {
		sp = "personal"
	}
	return runWalletOp(*dataDir, *netName, walletLiveCall{method: http.MethodGet, path: "/v1/wallet/context-key?space=" + sp, strict: true}, func(tb *server.Toolbox, ctx context.Context) (any, error) {
		return tb.ExecWalletContextKey(ctx, sp)
	})
}
