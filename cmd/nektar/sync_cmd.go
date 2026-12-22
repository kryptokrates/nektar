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
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
)

func cmdSync(args []string) error {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		printSyncHelp()
		return nil
	}
	sub := "status"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}

	fs := flag.NewFlagSet("sync "+sub, flag.ContinueOnError)
	getNet := registerNetworkFlags(fs, "")
	dataDir := fs.String("data-dir", "", "Data directory override")
	label := fs.String("label", "", "Human label for this laptop/device")
	hubFlag := fs.String("hub", "", "Comma-separated Hub URLs (defaults to active Mainnet/Testnet Hubs)")
	modeFlag := fs.String("mode", "", "Sync transport mode: auto (direct P2P first + Hub fallback) | p2p (zero-Hub direct) | ring | blogs")
	incLocked := fs.Bool("include-locked-vault", false, "Opt in to E2E-encrypted syncing of Locked Vault [!LOCK] notes (Secret Doors always stay device-local)")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON")
	pos, err := parseMemoryArgs(fs, rest)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printSyncHelp()
			return nil
		}
		return err
	}

	ctx := context.Background()
	req := syncCLIReq{
		netName:            getNet(),
		dataDir:            *dataDir,
		sub:                sub,
		pos:                pos,
		label:              *label,
		hubFlag:            *hubFlag,
		modeFlag:           *modeFlag,
		includeLockedVault: *incLocked,
		asJSON:             *asJSON,
	}
	dir := resolveMemoryDataDir(req.dataDir, req.netName)

	// Prefer talking to the live running `nektar serve` daemon so SSE loops start/update immediately.
	if info, ok := readRunningDaemonForSync(dir); ok {
		return runSyncViaDaemon(ctx, info, req)
	}
	return runSyncDirect(ctx, req)
}

type syncCLIReq struct {
	netName            string
	dataDir            string
	sub                string
	pos                []string
	label              string
	hubFlag            string
	modeFlag           string
	includeLockedVault bool
	asJSON             bool
}

func printSyncHelp() {
	fmt.Println(`Usage: nektar sync <subcommand> [flags]

Real-time E2E-encrypted multi-device P2P GASP sync (direct LAN/WAN QUIC at 0 sats, optional Hub fallback):
  status                      Show paired devices, direct P2P paths, and synced rulebooks
  pair [--label ...]          Generate a 10-minute one-time pairing code (nektarsync1.*)
  join <nektarsync1...>       Pair this laptop and pull all synced rulebooks immediately
  now                         Trigger an immediate push/pull + P2P digest catch-up cycle
  devices                     List paired & revoked devices
  revoke <device-id|pubkey>   Revoke a lost/stolen device and rotate the sync epoch key
  exclude <rulebook>          Keep a rulebook local-only (opt out of sync)
  include <rulebook>          Re-enable sync for an excluded rulebook
  mode <auto|p2p|ring|blogs>  Switch sync transport (default: auto = direct P2P first, Hub fallback)`)
}

func readRunningDaemonForSync(dataDir string) (server.DaemonInfo, bool) {
	if d, ok := server.DetectAnyLiveDaemon(dataDir); ok && d != nil && d.URL != "" {
		return *d, true
	}
	return server.DaemonInfo{}, false
}

func callLocalSyncAPI(ctx context.Context, info server.DaemonInfo, method, path string, body any) ([]byte, int, error) {
	cli := core.SafeHTTPClientForNetwork("memory", 30*time.Second)
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(info.URL, "/")+path, rdr)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	tok := resolveLiveOperatorToken(&info)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return raw, resp.StatusCode, nil
}

func splitHubCSV(raw string) []string {
	var out []string
	for p := range strings.SplitSeq(raw, ",") {
		if u := strings.TrimSpace(p); u != "" {
			out = append(out, u)
		}
	}
	return out
}

func runSyncViaDaemon(ctx context.Context, info server.DaemonInfo, req syncCLIReq) error {
	var (
		raw    []byte
		status int
		err    error
	)
	switch req.sub {
	case "status", "devices":
		raw, status, err = callLocalSyncAPI(ctx, info, http.MethodGet, "/v1/sync/status", nil)
	case "pair":
		body := map[string]any{
			"label":     req.label,
			"hubUrls":   splitHubCSV(req.hubFlag),
			"transport": req.modeFlag,
		}
		if req.includeLockedVault {
			body["includeLockedVault"] = true
		}
		raw, status, err = callLocalSyncAPI(ctx, info, http.MethodPost, "/v1/sync/pair", body)
	case "join":
		if len(req.pos) == 0 {
			return errors.New("usage: nektar sync join <nektarsync1...>")
		}
		body := map[string]any{
			"token": req.pos[0],
			"label": req.label,
		}
		if req.includeLockedVault {
			body["includeLockedVault"] = true
		}
		raw, status, err = callLocalSyncAPI(ctx, info, http.MethodPost, "/v1/sync/join", body)
	case "now":
		raw, status, err = callLocalSyncAPI(ctx, info, http.MethodPost, "/v1/sync/now", map[string]any{})
	case "revoke":
		if len(req.pos) == 0 {
			return errors.New("usage: nektar sync revoke <device-id-or-pubkey>")
		}
		raw, status, err = callLocalSyncAPI(ctx, info, http.MethodPost, "/v1/sync/revoke", map[string]any{"target": req.pos[0]})
	case "exclude":
		if len(req.pos) == 0 {
			return errors.New("usage: nektar sync exclude <rulebook>")
		}
		raw, status, err = callLocalSyncAPI(ctx, info, http.MethodPost, "/v1/sync/config", map[string]any{"excludeShard": req.pos[0]})
	case "include":
		if len(req.pos) == 0 {
			return errors.New("usage: nektar sync include <rulebook>")
		}
		raw, status, err = callLocalSyncAPI(ctx, info, http.MethodPost, "/v1/sync/config", map[string]any{"includeShard": req.pos[0]})
	case "mode":
		m := req.modeFlag
		if len(req.pos) > 0 {
			m = req.pos[0]
		}
		if m == "" {
			return errors.New("usage: nektar sync mode <auto|p2p|ring|blogs>")
		}
		raw, status, err = callLocalSyncAPI(ctx, info, http.MethodPost, "/v1/sync/config", map[string]any{"transport": m})
	default:
		printSyncHelp()
		return fmt.Errorf("unknown sync subcommand %q", req.sub)
	}
	if err != nil {
		return err
	}
	if req.asJSON {
		fmt.Println(string(raw))
		if status >= 400 {
			return fmt.Errorf("daemon returned HTTP %d", status)
		}
		return nil
	}
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if status >= 400 || m["ok"] == false {
		return fmt.Errorf("%v", m["error"])
	}
	printSyncHuman(req.sub, raw)
	return nil
}

func execDirectSyncAction(ctx context.Context, sw *judge.SyncWorker, req syncCLIReq) (map[string]any, error) {
	switch req.sub {
	case "status", "devices":
		return map[string]any{"ok": true, "status": sw.Status()}, nil
	case "pair":
		tok, payload, err := sw.Pair(ctx, req.label, splitHubCSV(req.hubFlag), req.modeFlag, bstack.DefaultSyncPairingTTL)
		if err != nil {
			return nil, err
		}
		if req.includeLockedVault {
			_ = sw.SetIncludeLockedVault(true)
			tok, payload, err = sw.Pair(ctx, req.label, splitHubCSV(req.hubFlag), req.modeFlag, bstack.DefaultSyncPairingTTL)
			if err != nil {
				return nil, err
			}
		}
		return map[string]any{"ok": true, "token": tok, "payload": payload, "status": sw.Status()}, nil
	case "join":
		if len(req.pos) == 0 {
			return nil, errors.New("usage: nektar sync join <nektarsync1...>")
		}
		res, err := sw.Join(ctx, req.pos[0], req.label)
		if err != nil {
			return nil, err
		}
		if req.includeLockedVault {
			_ = sw.SetIncludeLockedVault(true)
		}
		return map[string]any{"ok": true, "result": res, "status": sw.Status()}, nil
	case "now":
		res, err := sw.SyncNow(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "result": res, "status": sw.Status()}, nil
	case "revoke":
		if len(req.pos) == 0 {
			return nil, errors.New("usage: nektar sync revoke <device-id-or-pubkey>")
		}
		rot, err := sw.RevokeDevice(ctx, req.pos[0])
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "rotation": rot, "status": sw.Status()}, nil
	case "exclude", "include", "mode":
		if err := applyDirectSyncConfig(sw, req); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "status": sw.Status()}, nil
	default:
		printSyncHelp()
		return nil, fmt.Errorf("unknown sync subcommand %q", req.sub)
	}
}

func applyDirectSyncConfig(sw *judge.SyncWorker, req syncCLIReq) error {
	switch req.sub {
	case "exclude":
		if len(req.pos) == 0 {
			return errors.New("usage: nektar sync exclude <rulebook>")
		}
		return sw.ExcludeShard(req.pos[0])
	case "include":
		if len(req.pos) == 0 {
			return errors.New("usage: nektar sync include <rulebook>")
		}
		return sw.IncludeShard(req.pos[0])
	default:
		m := req.modeFlag
		if len(req.pos) > 0 {
			m = req.pos[0]
		}
		if m == "" {
			return errors.New("usage: nektar sync mode <auto|p2p|ring|blogs>")
		}
		return sw.SetTransport(m)
	}
}

func runSyncDirect(ctx context.Context, req syncCLIReq) error {
	rt, err := openRuntime(ctx, req.netName, req.dataDir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	sw := judge.NewSyncWorker(rt.mem, rt.disc.ActiveHosts, nil)
	defer sw.Stop()

	out, err := execDirectSyncAction(ctx, sw, req)
	if err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(out, "", "  ")
	if req.asJSON {
		fmt.Println(string(raw))
		return nil
	}
	printSyncHuman(req.sub, raw)
	return nil
}

func printSyncHuman(sub string, raw []byte) {
	var env struct {
		Token    string                    `json:"token"`
		Status   judge.SyncStatus         `json:"status"`
		Result   *judge.SyncNowResult     `json:"result"`
		Rotation *bstack.SyncEpochRotation `json:"rotation"`
	}
	if json.Unmarshal(raw, &env) != nil {
		fmt.Println(string(raw))
		return
	}
	st := env.Status
	switch sub {
	case "pair":
		fmt.Printf("Pairing code (valid 10 minutes, E2E encrypted, 0 sats):\n\n  %s\n\n", env.Token)
		fmt.Printf("On your second laptop, run:\n  nektar sync join %s\n  (or in Hermes chat: /nektar sync join %s)\n", env.Token, env.Token)
	case "join":
		fmt.Printf("Paired with sync group %s (epoch %d, transport=%s).\n", st.GroupID, st.Epoch, st.Transport)
		if env.Result != nil {
			fmt.Printf("Pulled %d frame(s), synced %d rulebook(s): %s\n", env.Result.PulledFrames, len(env.Result.AppliedShards), strings.Join(env.Result.AppliedShards, ", "))
		}
	case "now":
		if env.Result != nil {
			fmt.Printf("Sync complete via %s: pushed %d rulebook(s), pulled %d frame(s), applied %d rulebook(s).\n",
				env.Result.ActiveHub, env.Result.PushedShards, env.Result.PulledFrames, len(env.Result.AppliedShards))
		}
	case "revoke":
		if env.Rotation != nil {
			fmt.Printf("Revoked device %s and rotated group key to epoch %d.\n", env.Rotation.RevokedDeviceID, env.Rotation.NewEpoch)
		}
	default:
		if !st.Paired {
			fmt.Println("Multi-device sync: not paired yet.")
			fmt.Println("Run 'nektar sync pair' on one laptop, then 'nektar sync join <token>' on your other laptop (0 sats, E2E encrypted).")
			return
		}
		live := "disconnected"
		if st.SSEConnected {
			live = "live (SSE)"
		}
		fmt.Printf("Multi-device sync: paired (group=%s, epoch=%d, mode=%s, stream=%s)\n", st.GroupID, st.Epoch, st.Transport, live)
		if st.P2P != nil && st.P2P.Enabled {
			ext := ""
			if st.P2P.ExternalAddr != "" {
				ext = fmt.Sprintf(", mapped=%s via %s", st.P2P.ExternalAddr, st.P2P.PortMapProtocol)
			}
			fmt.Printf("Direct P2P GASP: %d peer(s) live (listen=%s%s | direct=%d B sent / %d B recv | hub=%d B sent)\n",
				st.P2P.ConnectedDirect, st.P2P.QUICListenAddr, ext,
				st.P2P.DirectBytesSent, st.P2P.DirectBytesRecv, st.HubBytesSent)
		}
		if st.ActiveHub != "" {
			fmt.Printf("Active Hub: %s\n", st.ActiveHub)
		}
		p2pByPub := make(map[string]string)
		if st.P2P != nil {
			for _, p := range st.P2P.Peers {
				if p.Connected {
					p2pByPub[strings.ToLower(p.PubHex)] = fmt.Sprintf("%s %dms", p.Path, p.LatencyMs)
				}
			}
		}
		zonePolicy := "Public + Working Memory (Locked Vault & Secret Doors stay device-local)"
		if st.IncludeLockedVault {
			zonePolicy = "Public + Working Memory + Locked Vault [!LOCK] (Secret Doors stay device-local)"
		}
		fmt.Printf("Access Zones: %s\n", zonePolicy)
		fmt.Printf("Synced rulebooks: %d | Memory spaces: %d | Devices: %d\n", st.SyncedShards, st.SyncedMemorySpaces, len(st.Devices))
		for _, d := range st.Devices {
			tag := "active"
			if d.RevokedAt > 0 {
				tag = "REVOKED"
			} else if d.DeviceID == st.LocalDeviceID {
				tag = "this device"
			} else if livePath, ok := p2pByPub[strings.ToLower(d.PubHex)]; ok {
				tag = livePath
			}
			lbl := d.Label
			if lbl == "" {
				lbl = d.DeviceID
			}
			fmt.Printf("  - %s (%s) [%s] pub=%s...\n", lbl, d.DeviceID, tag, d.PubHex[:min(12, len(d.PubHex))])
		}
		if len(st.Conflicts) > 0 {
			fmt.Printf("Conflicts (%d):\n", len(st.Conflicts))
			for _, c := range st.Conflicts {
				fmt.Printf("  ! %s: %s\n", c.Shard, c.Reason)
			}
		}
		if st.LastError != "" {
			fmt.Printf("Last warning: %s\n", st.LastError)
		}
	}
}
