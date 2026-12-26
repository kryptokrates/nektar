package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/server"
)

func runLiveLedgerInstance(ctx context.Context, info *server.DaemonInfo, shard, predsStr, outPath string) error {
	body := map[string]any{}
	if preds := parseStrCSV(predsStr); len(preds) > 0 {
		body["predicates"] = preds
	}
	out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/lawbook/"+url.PathEscape(shard)+"/instance", body)
	if err != nil {
		return err
	}
	if dest := strings.TrimSpace(outPath); dest != "" {
		raw, mErr := json.MarshalIndent(out, "", "  ")
		if mErr != nil {
			return mErr
		}
		if wErr := os.WriteFile(filepath.Clean(dest), raw, 0o600); wErr != nil { //nolint:gosec // explicit operator CLI output path
			return wErr
		}
	}
	return printPrettyJSON(out)
}

func runLiveLedgerExportZip(ctx context.Context, info *server.DaemonInfo, shard, outPath string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(info.URL, "/")+"/v1/lawbook/"+url.PathEscape(shard)+"/export", nil) //nolint:gosec // verified loopback daemon URL
	if err != nil {
		return err
	}
	if tok := resolveLiveOperatorToken(info); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req) //nolint:gosec // verified loopback daemon URL
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rawZip, rErr := io.ReadAll(resp.Body)
	if rErr != nil {
		return rErr
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("export lawbook %q failed (HTTP %d): %s", shard, resp.StatusCode, strings.TrimSpace(string(rawZip)))
	}
	dest := strings.TrimSpace(outPath)
	if dest == "" {
		dest = fmt.Sprintf("nektar-lawbook-%s.json", shard)
	}
	if err := os.WriteFile(filepath.Clean(dest), rawZip, 0o600); err != nil { //nolint:gosec // explicit operator CLI output path
		return err
	}
	return printPrettyJSON(map[string]any{"ok": true, "file": dest, "bytes": len(rawZip), "shard": shard})
}

func tryRunLiveLedgerSubcommand(ctx context.Context, info *server.DaemonInfo, sub, shard, predsStr, outPath string) (bool, error) {
	switch sub {
	case "list":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/lawbooks", nil)
		return true, firstErrOrPrint(out, err)
	case "state":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/lawbook/"+url.PathEscape(shard)+"/state", nil)
		return true, firstErrOrPrint(out, err)
	case "transitions":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, "/v1/ledger/"+url.PathEscape(shard)+"/transitions", nil)
		return true, firstErrOrPrint(out, err)
	case "instance":
		return true, runLiveLedgerInstance(ctx, info, shard, predsStr, outPath)
	case "rotate-epoch":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/lawbook/"+url.PathEscape(shard)+"/rotate-epoch", map[string]any{})
		return true, firstErrOrPrint(out, err)
	case "anchor":
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/anchor", map[string]any{"shard": shard})
		return true, firstErrOrPrint(out, err)
	case "export", "export-zip":
		return true, runLiveLedgerExportZip(ctx, info, shard, outPath)
	default:
		return false, nil
	}
}

func firstErrOrPrint(out any, err error) error {
	if err != nil {
		return err
	}
	return printPrettyJSON(out)
}
