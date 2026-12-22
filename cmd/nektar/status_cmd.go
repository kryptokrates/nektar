package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
)

func resolveMemoryDataDir(dataDirFlag, netFlag string) string {
	if d := strings.TrimSpace(dataDirFlag); d != "" {
		return d
	}
	if d := strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR")); d != "" {
		return d
	}
	return defaultDataDirForNetwork(resolveEffectiveNetworkForDir(netFlag, dataDirFlag))
}

func openMemoryNode(ctx context.Context, netName, dataDir string) (*judge.Service, func(), error) {
	rt, err := openRuntime(ctx, netName, dataDir, DefaultLocalPort)
	if err != nil {
		return nil, nil, err
	}
	return rt.mem, rt.closeFn, nil
}

// parseMemoryArgs reorders flags before positional arguments so callers can pass flags anywhere.
func parseMemoryArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flagArgs = append(flagArgs, a)
			if flagTakesValue(fs, a) && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		posArgs = append(posArgs, a)
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	posArgs = append(posArgs, fs.Args()...)
	return posArgs, nil
}

func flagTakesValue(fs *flag.FlagSet, arg string) bool {
	raw := strings.TrimLeft(arg, "-")
	if raw == "h" || raw == "help" || strings.ContainsRune(raw, '=') {
		return false
	}
	f := fs.Lookup(raw)
	if f == nil {
		return false
	}
	if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
		return false
	}
	return true
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override (testnet|main|memory)")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	verbose := fs.Bool("verbose", false, "Include optional wallet and SpendGuard details even when unfunded")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if info, ok := detectDaemon(*dataDir, *netName); ok {
		if out, err := callLiveAPI(info, http.MethodGet, "/v1/status", nil); err == nil {
			if *asJSON {
				return printJSON(out)
			}
			printStatusHuman(info, out, *verbose)
			return nil
		}
	}
	effectiveNet := resolveEffectiveNetworkForDir(*netName, *dataDir)
	dir := strings.TrimSpace(*dataDir)
	if dir == "" {
		dir = defaultDataDirForNetwork(effectiveNet)
	}
	if effectiveNet != "memory" {
		if _, err := os.Stat(dir + string(os.PathSeparator) + "nektar.sqlite"); os.IsNotExist(err) {
			stopped := map[string]any{
				"running": false,
				"network": effectiveNet,
				"dataDir": dir,
				"next":    "Start your node with `nektar up`",
			}
			if *asJSON {
				return printJSON(stopped)
			}
			fmt.Printf("nektar status: STOPPED (uninitialized · %s · %s)\n  Next: run `nektar up`\n", effectiveNet, dir)
			return nil
		}
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, effectiveNet, *dataDir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	st := server.BuildStatus(ctx, rt.mem)
	if *asJSON {
		return printJSON(st)
	}
	printStatusHuman(nil, st, *verbose)
	return nil
}

func isPositiveSatBalance(v any) bool {
	switch n := v.(type) {
	case float64:
		return n > 0
	case uint64:
		return n > 0
	case int64:
		return n > 0
	case int:
		return n > 0
	default:
		s := strings.TrimSpace(fmt.Sprintf("%v", v))
		return s != "" && s != "0" && s != "<nil>"
	}
}

func printStatusHuman(daemon *server.DaemonInfo, raw any, verbose bool) {
	m, ok := raw.(map[string]any)
	if !ok {
		_ = printJSON(raw)
		return
	}
	var b strings.Builder
	if daemon != nil {
		fmt.Fprintf(&b, "nektar status: UP at %s (%s · pid %d)\n", daemon.URL, m["network"], daemon.PID)
	} else {
		fmt.Fprintf(&b, "nektar status: STOPPED (offline snapshot · %s)\n", m["network"])
	}
	fmt.Fprintf(&b, "  identity     : %v\n", m["identityPub"])
	fmt.Fprintf(&b, "  law books    : %v\n", m["shards"])
	fmt.Fprintf(&b, "  policy       : %v\n", m["policyHash"])
	if netStr := fmt.Sprintf("%v", m["network"]); netStr != "" && netStr != "memory" {
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		if hRow, _, okH := fetchCompanionHygieneCheck(ctx, netStr); okH {
			fmt.Fprintf(&b, "  memory       : %v\n", hRow["detail"])
		}
		cancel()
	}
	if verbose || isPositiveSatBalance(m["balanceSats"]) {
		fmt.Fprintf(&b, "  wallet       : %v (%v sats · %v UTXO(s))\n", m["fundAddress"], m["balanceSats"], m["utxos"])
		if sg, ok := m["spendGuard"].(map[string]any); ok {
			fmt.Fprintf(&b, "  spend guard  : %v/%v sats today (maxFee=%v, txCount=%v)\n",
				sg["spentToday"], sg["maxPerDay"], sg["maxFee"], sg["txCount"])
		}
	} else {
		fmt.Fprintf(&b, "  timestamping : free automatic mode (0-sat sponsored; run 'nektar wallet' for optional self-funding)\n")
	}
	fmt.Print(formatConsoleText(b.String()))
}
