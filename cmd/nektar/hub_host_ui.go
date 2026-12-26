package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar-frontend/localapp"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/policy"
)

func buildLocalAppHubHost(opts cli.RootOptions, effNet, resolvedDir string) *localapp.HubHost {
	return &localapp.HubHost{
		Canary: func(ctx context.Context, hubsCSV string) (any, error) {
			return execLocalAppHubCanary(ctx, effNet, hubsCSV)
		},
		LocalOp: func(ctx context.Context, op, port, domain string) (map[string]any, error) {
			return execLocalAppSelfHostedHub(ctx, opts, effNet, op, port, domain)
		},
		Moderate: func(ctx context.Context, op, entry, reason, hubURL string, blind bool) (map[string]any, error) {
			return execLocalAppHubModerate(ctx, effNet, resolvedDir, op, entry, reason, hubURL, blind)
		},
	}
}

func execLocalAppHubCanary(ctx context.Context, effNet, hubsCSV string) (any, error) {
	var urls []string
	for part := range strings.SplitSeq(hubsCSV, ",") {
		u := strings.TrimRight(strings.TrimSpace(part), "/")
		if u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		if strings.EqualFold(effNet, "testnet") || strings.EqualFold(effNet, "test") {
			urls = []string{"https://testnet.nektar.run"}
		} else {
			urls = []string{"https://overlay.nektar.run", "https://overlay2.nektar.run"}
		}
	}
	pCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	client := sysutil.SafeHTTPClient(sysutil.SafeHTTPOpts{
		Timeout:      10 * time.Second,
		AllowPrivate: true,
	})
	rep := canaryReport{
		OK:           true,
		CheckedAtUTC: time.Now().UTC().Format(time.RFC3339),
		ParityOK:     true,
	}
	for _, base := range urls {
		res := probeCanaryHub(pCtx, client, base, 2)
		if !res.ReadyOK || !res.ManifestOK || !res.LookupOK {
			rep.OK = false
		}
		rep.Hubs = append(rep.Hubs, res)
	}
	if len(rep.Hubs) >= 2 {
		baseTopics := rep.Hubs[0].TopicCount
		for _, h := range rep.Hubs[1:] {
			diff := baseTopics - h.TopicCount
			if diff < 0 {
				diff = -diff
			}
			if diff > 16 {
				rep.ParityOK = false
				rep.ParityNote = fmt.Sprintf("topic count divergence >16 between %s (%d) and %s (%d)",
					rep.Hubs[0].URL, baseTopics, h.URL, h.TopicCount)
			}
		}
	}
	return rep, nil
}

func execLocalAppSelfHostedHub(ctx context.Context, _ cli.RootOptions, effNet, op, port, domain string) (map[string]any, error) {
	dir := defaultHubDir()
	switch op {
	case "status":
		return inspectLocalSelfHostedHubStatus(ctx, dir), nil
	case "up":
		hubPort := strings.TrimSpace(port)
		if hubPort == "" {
			hubPort = readHubEnvPort(dir)
		}
		args := []string{"hub", "up", "--native", "--port", hubPort}
		if strings.EqualFold(effNet, "testnet") || strings.EqualFold(effNet, "test") {
			args = append(args, "--testnet")
		} else {
			args = append(args, "--mainnet")
		}
		if cleanDom := strings.TrimSpace(domain); cleanDom != "" {
			args = append(args, "--domain", cleanDom)
		}
		out, err := runSelfCLICaptured(ctx, args...)
		if err != nil {
			return nil, err
		}
		st := inspectLocalSelfHostedHubStatus(ctx, dir)
		st["detail"] = strings.TrimSpace(string(out))
		return st, nil
	case "down":
		out, err := runSelfCLICaptured(ctx, "hub", "down")
		if err != nil {
			return nil, err
		}
		st := inspectLocalSelfHostedHubStatus(ctx, dir)
		st["detail"] = strings.TrimSpace(string(out))
		return st, nil
	case "logs":
		logPath := filepath.Join(dir, "hub.log")
		raw, err := os.ReadFile(logPath) //nolint:gosec // operator-owned ~/.nektar-hub/hub.log
		if err != nil {
			return map[string]any{"ok": true, "dir": dir, "logs": ""}, nil
		}
		if len(raw) > 12288 {
			raw = raw[len(raw)-12288:]
		}
		return map[string]any{"ok": true, "dir": dir, "logs": string(raw)}, nil
	default:
		return nil, fmt.Errorf("unknown local hub operation %q", op)
	}
}

func inspectLocalSelfHostedHubStatus(ctx context.Context, dir string) map[string]any {
	port := readHubEnvPort(dir)
	_, hasCompose := os.Stat(filepath.Join(dir, "compose.yaml"))
	_, hasService := os.Stat(filepath.Join(dir, "nektar-hub.service"))
	_, hasEnv := os.Stat(filepath.Join(dir, ".env"))
	configured := hasCompose == nil || hasService == nil || hasEnv == nil
	baseURL := "http://127.0.0.1:" + port
	running := false
	var readyz map[string]any
	sCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(sCtx, http.MethodGet, baseURL+"/readyz", nil)
	if err == nil {
		if resp, rErr := (&http.Client{Timeout: 1500 * time.Millisecond}).Do(req); rErr == nil { //nolint:gosec // strictly 127.0.0.1:<port>/readyz
			if resp.StatusCode == http.StatusOK {
				running = true
				_ = json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(&readyz)
			}
			_ = resp.Body.Close()
		}
	}
	return map[string]any{
		"ok":         true,
		"dir":        dir,
		"port":       port,
		"url":        baseURL,
		"configured": configured,
		"running":    running,
		"readyz":     readyz,
	}
}

func execLocalAppHubModerate(ctx context.Context, effNet, resolvedDir, op, entry, reason, hubURL string, blind bool) (map[string]any, error) {
	path := resolveModerateDenyPath("", resolvedDir, effNet)
	dl := policy.NewDenyList(path, "", "")
	switch op {
	case "list":
		return map[string]any{"ok": true, "denyFile": path, "rules": dl.Rules()}, nil
	case "block", "tombstone":
		if entry == "" {
			return nil, errors.New("entry (<kind:value>) is required")
		}
		if reason == "" {
			reason = "unavailable for operator policy reasons"
		}
		stored, err := dl.AddRule(entry, reason, blind)
		if err != nil {
			return nil, err
		}
		purgedLive := false
		if op == "tombstone" {
			targetHub := hubURL
			if targetHub == "" {
				targetHub = "http://127.0.0.1:" + readHubEnvPort(defaultHubDir())
			}
			if sysutil.IsLoopbackEndpointURL(targetHub) {
				payload, _ := json.Marshal(map[string]any{"entry": entry, "reason": reason, "blind": blind})
				tCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
				req, rErr := http.NewRequestWithContext(tCtx, http.MethodPost, strings.TrimRight(targetHub, "/")+"/admin/tombstone", bytes.NewReader(payload))
				if rErr == nil {
					req.Header.Set("Content-Type", "application/json")
					if resp, dErr := (&http.Client{Timeout: 4 * time.Second}).Do(req); dErr == nil { //nolint:gosec // loopback-verified above
						_, _ = io.Copy(io.Discard, resp.Body)
						_ = resp.Body.Close()
						purgedLive = resp.StatusCode == http.StatusOK
					}
				}
				cancel()
			}
		}
		return map[string]any{
			"ok":         true,
			"entry":      stored,
			"tombstone":  op == "tombstone",
			"purgedLive": purgedLive,
			"denyFile":   path,
			"rules":      dl.Rules(),
		}, nil
	case "unblock":
		if entry == "" {
			return nil, errors.New("entry is required")
		}
		if err := dl.RemoveRule(entry); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "denyFile": path, "rules": dl.Rules()}, nil
	default:
		return nil, fmt.Errorf("unknown moderation operation %q", op)
	}
}
