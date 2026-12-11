package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/server"
)

type opsSyncFlags struct {
	dataDir     string
	netName     string
	memName     string
	peer        string
	invite      string
	blogsStream string
	borgHall    string
	mutual      bool
	priceSats   uint64
	durationSec int64
}

func parseOpsSyncFlags(args []string) (opsSyncFlags, error) {
	var f opsSyncFlags
	fs := flag.NewFlagSet("ops sync", flag.ContinueOnError)
	fs.StringVar(&f.dataDir, "data-dir", "", "data directory override")
	fs.StringVar(&f.netName, "network", "", "network override")
	fs.StringVar(&f.memName, "memory", "", "memory name to push, share, join into, or revoke")
	fs.StringVar(&f.peer, "peer", "", "peer compressed pubkey or <name>@<domain> handle")
	fs.StringVar(&f.invite, "invite", "", "base64 sealed subscription invite token")
	fs.StringVar(&f.blogsStream, "stream", "", "optional LightBSV blogs stream override")
	fs.StringVar(&f.borgHall, "borg-hall", "", "optional on-chain LightBSV borg hall name")
	fs.BoolVar(&f.mutual, "mutual", false, "also ask peer to share back its 1-way stream into this memory")
	fs.Uint64Var(&f.priceSats, "price-sats", 0, "optional subscription price in satoshis")
	fs.Int64Var(&f.durationSec, "duration-sec", 0, "optional finite subscription duration in seconds")
	if _, err := parseMemoryArgs(fs, args); err != nil {
		return f, err
	}
	return f, nil
}

func cmdOpsSync(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		fmt.Println(`nektar ops sync — Unified 1-way LightBSV subscriptions & cross-machine sync (blogs + borg + bstore + bbox)

Usage:
  nektar ops sync enable  [--data-dir <dir>] [--network main|testnet]
  nektar ops sync disable [--data-dir <dir>] [--network main|testnet]
  nektar ops sync status  [--data-dir <dir>] [--network main|testnet]
  nektar ops sync now     [--memory <name>] [--data-dir <dir>] [--network main|testnet]
  nektar ops sync share   --memory <name> --peer <pubkey|handle> [--mutual] [--price-sats 0] [--duration-sec 0]
  nektar ops sync join    --invite <b64> [--memory <local-name>]
  nektar ops sync revoke  --memory <name> --peer <pubkey|handle>`)
		return nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	f, err := parseOpsSyncFlags(args[1:])
	if err != nil {
		return err
	}
	if info, ok := detectDaemon(f.dataDir, f.netName); ok {
		return runOpsSyncDaemon(info, sub, f)
	}
	return runOpsSyncOffline(sub, f)
}

func runOpsSyncDaemon(info *server.DaemonInfo, sub string, f opsSyncFlags) error {
	if sub == "status" {
		out, err := callLiveAPI(info, http.MethodGet, "/v1/sync/status", nil)
		if err != nil {
			return err
		}
		return printJSON(out)
	}
	out, err := callLiveAPI(info, http.MethodPost, "/v1/sync", map[string]any{
		"action":      sub,
		"memory":      strings.TrimSpace(f.memName),
		"peer":        strings.TrimSpace(f.peer),
		"invite":      strings.TrimSpace(f.invite),
		"blogsStream": strings.TrimSpace(f.blogsStream),
		"borgHall":    strings.TrimSpace(f.borgHall),
		"mutual":      f.mutual,
		"priceSats":   f.priceSats,
		"durationSec": f.durationSec,
	})
	if err != nil {
		return err
	}
	return printJSON(out)
}

func runOpsSyncOffline(sub string, f opsSyncFlags) error {
	ctx := context.Background()
	rt, err := openRuntime(ctx, f.netName, resolveMemoryDataDir(f.dataDir, f.netName), DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	broker := market.NewBroker(rt.mem, rt.mkt, rt.disc, market.BrokerConfig{})
	resolvePeer := func(raw string) string {
		p := strings.TrimSpace(raw)
		if len(p) != 66 && rt.disc != nil {
			if pi, ok := rt.disc.ResolveHandle(p); ok && pi.Pub != "" {
				return pi.Pub
			}
		}
		return p
	}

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
		return runOpsSyncNowOffline(ctx, broker, strings.TrimSpace(f.memName))
	case "push":
		return runOpsSyncPushOffline(ctx, broker, strings.TrimSpace(f.memName))
	case "share":
		res, sErr := broker.ShareMemorySubscription(ctx, market.UnifiedSubShareInput{
			Memory:      strings.TrimSpace(f.memName),
			PeerPub:     resolvePeer(f.peer),
			Mutual:      f.mutual,
			PriceSats:   f.priceSats,
			DurationSec: f.durationSec,
			BlogsStream: strings.TrimSpace(f.blogsStream),
			BorgHall:    strings.TrimSpace(f.borgHall),
			SendBbox:    true,
		})
		if sErr != nil {
			return sErr
		}
		return printJSON(res)
	case "join":
		subRow, jErr := broker.JoinMemorySubscription(ctx, market.UnifiedSubJoinInput{
			InviteToken: strings.TrimSpace(f.invite),
			LocalMemory: strings.TrimSpace(f.memName),
		})
		if jErr != nil {
			return jErr
		}
		return printJSON(map[string]any{"ok": true, "subscription": subRow})
	case "revoke":
		res, rErr := broker.RevokeSubscriptionPeer(ctx, strings.TrimSpace(f.memName), resolvePeer(f.peer))
		if rErr != nil {
			return rErr
		}
		return printJSON(res)
	default:
		return fmt.Errorf("unknown sync subcommand %q (want enable|disable|status|now|push|share|join|revoke)", sub)
	}
}

func runOpsSyncNowOffline(ctx context.Context, broker *market.Broker, target string) error {
	pullRes, err := broker.PullDeviceSyncNow(ctx)
	if err != nil {
		return err
	}
	out := map[string]any{"ok": true, "status": broker.DeviceSyncStatus(), "pull": pullRes}
	if target != "" {
		if pubRes, pubErr := broker.PublishSubscriptionDelta(ctx, target); pubErr == nil && pubRes != nil {
			out["subscriptionPush"] = pubRes
		}
		if broker.DeviceSyncEnabled() {
			pushRes, pushErr := broker.PushDeviceSyncDelta(ctx, target)
			if pushErr != nil {
				return pushErr
			}
			out["push"] = pushRes
		}
	}
	return printJSON(out)
}

func runOpsSyncPushOffline(ctx context.Context, broker *market.Broker, target string) error {
	if pubRes, pubErr := broker.PublishSubscriptionDelta(ctx, target); pubErr == nil {
		return printJSON(pubRes)
	}
	pushRes, err := broker.PushDeviceSyncDelta(ctx, target)
	if err != nil {
		return err
	}
	return printJSON(pushRes)
}
