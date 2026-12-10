package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/kryptokrates/nektar/internal/market"
)

func cmdOpsSync(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		fmt.Println(`nektar ops sync — Zero-plaintext cross-machine personal sync over LightBSV Hubs

Usage:
  nektar ops sync enable  [--data-dir <dir>] [--network main|testnet]
  nektar ops sync disable [--data-dir <dir>] [--network main|testnet]
  nektar ops sync status  [--data-dir <dir>] [--network main|testnet]
  nektar ops sync now     [--memory <name>] [--data-dir <dir>] [--network main|testnet]`)
		return nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	fs := flag.NewFlagSet("ops sync", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "data directory override")
	netName := fs.String("network", "", "network override")
	memName := fs.String("memory", "", "optional memory name to push delta for")
	if _, err := parseMemoryArgs(fs, args[1:]); err != nil {
		return err
	}

	if info, ok := detectDaemon(*dataDir, *netName); ok {
		if sub == "status" {
			out, err := callLiveAPI(info, http.MethodGet, "/v1/sync/status", nil)
			if err != nil {
				return err
			}
			return printJSON(out)
		}
		out, err := callLiveAPI(info, http.MethodPost, "/v1/sync", map[string]any{
			"action": sub,
			"memory": strings.TrimSpace(*memName),
		})
		if err != nil {
			return err
		}
		return printJSON(out)
	}

	ctx := context.Background()
	rt, err := openRuntime(ctx, *netName, resolveMemoryDataDir(*dataDir, *netName), DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	broker := market.NewBroker(rt.mem, rt.mkt, rt.disc, market.BrokerConfig{})
	switch sub {
	case "enable":
		if err := broker.SetDeviceSyncEnabled(true); err != nil {
			return err
		}
		return printJSON(broker.DeviceSyncStatus())
	case "disable":
		if err := broker.SetDeviceSyncEnabled(false); err != nil {
			return err
		}
		return printJSON(broker.DeviceSyncStatus())
	case "status":
		return printJSON(broker.DeviceSyncStatus())
	case "now", "pull":
		pullRes, pErr := broker.PullDeviceSyncNow(ctx)
		if pErr != nil {
			return pErr
		}
		out := map[string]any{"ok": true, "status": broker.DeviceSyncStatus(), "pull": pullRes}
		if target := strings.TrimSpace(*memName); target != "" && broker.DeviceSyncEnabled() {
			pushRes, pushErr := broker.PushDeviceSyncDelta(ctx, target)
			if pushErr != nil {
				return pushErr
			}
			out["push"] = pushRes
		}
		return printJSON(out)
	case "push":
		pushRes, pushErr := broker.PushDeviceSyncDelta(ctx, strings.TrimSpace(*memName))
		if pushErr != nil {
			return pushErr
		}
		return printJSON(pushRes)
	default:
		return fmt.Errorf("unknown sync subcommand %q (want enable|disable|status|now|push)", sub)
	}
}
